// Package controllerapp is the vibed-controller bootstrap: flags, manager,
// reconciler wiring and run loop.
//
// The controller is the data-plane half of vibeD: vibed-api creates VibedApp
// CRs and this reconciles them through the lifecycle in refactor.md §5.3. It is
// meant to run as a Deployment with leader election enabled, so multiple
// replicas can be scheduled for HA without competing reconciles.
//
// cmd/vibed-controller is a thin wrapper around Main. An out-of-tree
// controller build adds runtime backends by importing their module for its
// init() side effect and calling Main:
//
//	import (
//	    _ "example.org/vibed-backend-foo" // calls plugin.RegisterRuntimeBackend
//	    "github.com/vibed-project/vibeD/pkg/controllerapp"
//	)
//
//	func main() { controllerapp.Main() }
package controllerapp

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	toolscache "k8s.io/client-go/tools/cache"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/vibed-project/vibeD/crds"
	"github.com/vibed-project/vibeD/internal/config"
	"github.com/vibed-project/vibeD/internal/controller"
	"github.com/vibed-project/vibeD/internal/crdupgrade"
	"github.com/vibed-project/vibeD/internal/meter"
	"github.com/vibed-project/vibeD/internal/sandboxauth"
	"github.com/vibed-project/vibeD/internal/tarball"
	"github.com/vibed-project/vibeD/internal/templatevalidate"
	"github.com/vibed-project/vibeD/internal/workerd"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

var scheme = runtime.NewScheme()

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(vibedv1.AddToScheme(scheme))
}

// stringList is a repeatable string flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

// Main runs vibed-controller until it receives a termination signal. It exits
// the process on a fatal setup error.
func Main() {
	var laneBackends stringList
	appHealth := controller.DefaultHealthConfig()
	var appHealthEnabled, appHealthBuiltin bool
	var (
		metricsAddr          string
		probeAddr            string
		enableLeaderElection bool
		domain               string
		urlScheme            string
		urlPort              string
		validateImages       bool
		strictValidation     bool
		poolNamespace        string
		agentToken           string
		agentSigningKey      string
		agentSigningKeyNext  string
		workerdReplicas      int
		workerdControlPort   int
		workerdService       string
		workerdNamespace     string
		workerdAuth          string
		workerdResync        time.Duration
		upgradeCRDs          bool
		sourceConfig         string
		jobsEnabled          bool
		jobRuntimeClass      string
		jobNodeSelector      stringList
		jobTolerations       string
		jobNetworkPolicies   bool
		jobAllowedServices   stringList
		jobHTTPProxy         string
	)

	flag.StringVar(&metricsAddr, "metrics-bind-address", ":8081", "Address the metrics endpoint binds to.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8082", "Address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. Required for HA.")
	flag.StringVar(&domain, "vibed-domain", "vibed.example.com",
		"DNS suffix used to build app URLs in the stub Router.")
	flag.StringVar(&urlScheme, "app-url-scheme", "https",
		"URL scheme for published app URLs. Set 'http' in dev (Caddy serves plain HTTP).")
	flag.StringVar(&urlPort, "app-url-port", "",
		"Optional port appended to app URLs (dev: the host port reaching Caddy, e.g. 18080). Empty in prod.")
	flag.BoolVar(&validateImages, "validate-images", true,
		"Validate warm-pool base images (BYO contract) and hard-gate deploys whose image is invalid. Disable for trusted/air-gapped installs.")
	flag.BoolVar(&strictValidation, "template-validation-strict", false,
		"Strict gate: hold claims (the app waits in Claiming) for slots without a Valid recorded result AND when the warm-pool pod's current ImageID drifts from the validated digest (mutable-tag bypass guard), until the slot is (re-)validated. Default: fail-open while a slot is not yet validated.")
	flag.StringVar(&poolNamespace, "pool-namespace", "vibed-pools",
		"Namespace where SandboxWarmPool / SandboxTemplate live (matches templates/*/template.yaml).")
	flag.StringVar(&agentToken, "agent-token", os.Getenv("VIBED_AGENT_TOKEN"),
		"Bearer token sent to vibed-agent's control API. Defaults to $VIBED_AGENT_TOKEN (wired from the vibed-agent-token Secret). Empty = no auth header sent.")
	flag.StringVar(&agentSigningKey, "agent-signing-key", os.Getenv("VIBED_AGENT_SIGNING_KEY"),
		"Ed25519 private key (PKCS#8 PEM) for per-sandbox agent tokens, or a secret reference such as file:/path or a registered scheme. "+
			"When set, pods annotated "+controller.AgentAuthAnnotation+"="+controller.AgentAuthJWTv1+" get tokens bound to their UID and the action; "+
			"other pods get --agent-token. Defaults to $VIBED_AGENT_SIGNING_KEY. Empty = shared token only (legacy).")
	flag.StringVar(&agentSigningKeyNext, "agent-signing-key-next", os.Getenv("VIBED_AGENT_SIGNING_KEY_NEXT"),
		"Rotation: the NEXT signing key. Its public key is published alongside the current one so sandboxes accept both; it is not used to sign. Same formats as --agent-signing-key.")
	flag.IntVar(&workerdReplicas, "workerd-replicas", 0,
		"workerd StatefulSet size. 0 disables the fast lane (workerd apps fail to deploy).")
	flag.IntVar(&workerdControlPort, "workerd-control-port", 9200,
		"Loader control-API port on each workerd replica.")
	flag.StringVar(&workerdService, "workerd-service", "vibed-workerd",
		"Headless Service / StatefulSet name for workerd (used to build per-replica DNS).")
	flag.StringVar(&workerdNamespace, "workerd-namespace", "vibed-system",
		"Namespace the workerd StatefulSet runs in.")
	flag.StringVar(&workerdAuth, "workerd-auth", "legacy",
		"How the controller authenticates to the workerd loaders: legacy (shared --agent-token) or jwt (per-replica tokens; needs --agent-signing-key, and the loaders must run with VIBED_AGENT_AUTH=jwt).")
	flag.DurationVar(&workerdResync, "workerd-resync-interval", controller.DefaultFastLaneResync,
		"How often each Ready fast-lane app is checked against its workerd loader and redeployed if its worker is gone (e.g. after the loader pod was replaced). Must be > 0.")
	flag.BoolVar(&appHealthEnabled, "app-health", true,
		"Keep checking Ready apps and report those that stopped serving as unavailable. Covers the workerd fast lane and runtime backends that report health.")
	flag.BoolVar(&appHealthBuiltin, "app-health-builtin", false,
		"Also check apps on the built-in agent-sandbox backend, through vibed-agent's /status: is the app's process running and accepting connections. Needs --app-health.")
	flag.DurationVar(&appHealth.Interval, "app-health-interval", appHealth.Interval,
		"Time between health checks of an app that is available.")
	flag.DurationVar(&appHealth.SuspectInterval, "app-health-suspect-interval", appHealth.SuspectInterval,
		"Time until the next check after a failed one, while the app still counts as available.")
	flag.DurationVar(&appHealth.UnavailableInterval, "app-health-unavailable-interval", appHealth.UnavailableInterval,
		"Time between health checks of an app that is unavailable.")
	flag.IntVar(&appHealth.FailureThreshold, "app-health-failure-threshold", appHealth.FailureThreshold,
		"Failed checks in a row after which an app is unavailable.")
	flag.IntVar(&appHealth.SuccessThreshold, "app-health-success-threshold", appHealth.SuccessThreshold,
		"Passed checks in a row after which an unavailable app is available again.")
	flag.DurationVar(&appHealth.Timeout, "app-health-timeout", appHealth.Timeout, "Timeout of one health check.")
	flag.IntVar(&appHealth.Concurrency, "app-health-concurrency", appHealth.Concurrency, "Health checks running at once.")
	flag.BoolVar(&upgradeCRDs, "upgrade-crds", true,
		"At startup, bring the installed vibeD CRDs up to this controller's schema (Helm never upgrades CRDs). "+
			"Needs get+update on the CRDs; never creates one.")
	flag.StringVar(&sourceConfig, "source-config", "",
		"Path to the vibeD config file (the API server's vibed.yaml). Only storage.tarball is read: with the s3 backend the controller "+
			"pre-signs a fresh GET URL from each app's stored s3:// source reference whenever it hands the source to an agent or the fast lane, "+
			"so it needs the same bucket and credentials as the API server. Empty = source references are passed through unchanged (served backend).")
	flag.BoolVar(&jobsEnabled, "jobs", false,
		"Run VibedJobs: container images run to completion once, each in its own Pod. Needs the VibedJob CRD (deploy/helm/vibed/crds/vibed.dev_vibedjobs.yaml).")
	flag.StringVar(&jobRuntimeClass, "job-runtime-class", "",
		"RuntimeClass of every job Pod, such as kata-qemu. Empty runs jobs under the cluster default, without VM isolation.")
	flag.Var(&jobNodeSelector, "job-node-selector",
		"Node label every job Pod must match, as key=value (repeatable), such as the label of the nodes that can run Kata.")
	flag.BoolVar(&jobNetworkPolicies, "job-network-policies", false,
		"Open each job's allowedServices with a NetworkPolicy of its own. Set it when a NetworkPolicy limits job Pods' egress.")
	flag.Var(&jobAllowedServices, "job-allowed-service",
		"In-cluster Service jobs may be allowed to reach, as namespace/service:port (repeatable). None refuses them all.")
	flag.StringVar(&jobHTTPProxy, "job-http-proxy", "",
		"URL of the egress proxy, set as HTTP_PROXY and HTTPS_PROXY in every job. Empty sets none.")
	flag.StringVar(&jobTolerations, "job-tolerations", "",
		"Tolerations of every job Pod, as a JSON list of Kubernetes Toleration objects.")
	flag.Var(&laneBackends, "lane-backend",
		"Runtime backend for new apps on a lane, as lane=backend (repeatable), e.g. general=mybackend. "+
			"Lanes not listed use the built-in agent-sandbox backend. Plugin backends must be compiled into this controller build.")
	zapOpts := zap.Options{Development: false}
	zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	restCfg := ctrl.GetConfigOrDie()
	if upgradeCRDs {
		// Before the manager starts, so its informers see the new schema.
		// Failures are logged, not fatal: an old schema only means new
		// status fields are dropped, which every caller tolerates.
		upgradeInstalledCRDs(restCfg, logger)
	}

	mgr, err := ctrl.NewManager(restCfg, ctrl.Options{
		Scheme: scheme,
		// Scope the informer cache to vibeD-managed objects. Without this the
		// first cached read of a GVK starts an all-namespaces informer for the
		// whole type — e.g. one per-app Service Get would cache every Service
		// in the cluster. See controller.ManagerCacheOptions for the per-GVK
		// audit of why each scope is safe.
		Cache:                   controller.ManagerCacheOptions(poolNamespace),
		Metrics:                 metricsserver.Options{BindAddress: metricsAddr},
		HealthProbeBindAddress:  probeAddr,
		LeaderElection:          enableLeaderElection,
		LeaderElectionID:        "vibed-controller.vibed.dev",
		LeaderElectionNamespace: os.Getenv("POD_NAMESPACE"),
	})
	if err != nil {
		fatal(logger, "manager init", err)
	}

	// Usage meter: Prometheus by default; an out-of-tree controller build can
	// register a different sink (e.g. a billing sink) to receive app lifecycle
	// events.
	meterSink, err := meter.Build(meter.Deps{})
	if err != nil {
		logger.Error("failed to build usage meter", "error", err)
		os.Exit(1)
	}

	// Plugin runtime backends compiled into this build (pkg/plugin
	// RegisterRuntimeBackend), and the lane mapping that selects them. Both
	// fail startup on a mistake rather than failing apps later.
	// The agent signing key is loaded before the backends are built, so
	// plugin backends can mint per-sandbox agent tokens too.
	var agentSigner *sandboxauth.Signer
	var agentPubKeys []ed25519.PublicKey
	var backendAuth *controller.BackendAgentAuth
	if agentSigningKey != "" {
		signer, pubKeys, err := loadAgentSigningKeys(context.Background(), agentSigningKey, agentSigningKeyNext)
		if err != nil {
			fatal(logger, "agent signing key", err)
		}
		agentSigner, agentPubKeys = signer, pubKeys
		var pemKeys []byte
		for _, k := range pubKeys {
			b, err := sandboxauth.MarshalPublicKeyPEM(k)
			if err != nil {
				fatal(logger, "agent public keys", err)
			}
			pemKeys = append(pemKeys, b...)
		}
		backendAuth = controller.NewBackendAgentAuth("", func(aud, act string) (string, error) {
			return signer.Mint(aud, act, sandboxauth.MaxTTL)
		}, pemKeys)
	}
	backends, err := controller.BuildBackends(controller.BackendDeps{
		Client:        mgr.GetClient(),
		PoolNamespace: poolNamespace,
		AgentAuth:     backendAuth,
	})
	if err != nil {
		fatal(logger, "runtime backends", err)
	}
	laneMap, err := controller.ParseLaneBackends(laneBackends, backends)
	if err != nil {
		fatal(logger, "lane backends", err)
	}
	if len(backends) > 0 || len(laneMap) > 0 {
		logger.Info("runtime backends", "plugins", controller.RegisteredBackends(), "lanes", laneMap)
	}

	// Agent credentials. With a signing key, every inject is resolved to its
	// pod first: jwt pods get a token bound to their UID and the action, older
	// pods the shared token. Without one, the shared token is sent as before.
	var injectCreds controller.AgentCredentials = controller.StaticAgentToken(agentToken)
	if workerdAuth != "legacy" && workerdAuth != "jwt" {
		fatal(logger, "flags", fmt.Errorf("--workerd-auth must be legacy or jwt, got %q", workerdAuth))
	}
	if workerdResync <= 0 {
		fatal(logger, "flags", fmt.Errorf("--workerd-resync-interval must be > 0, got %s", workerdResync))
	}
	if workerdAuth == "jwt" && agentSigningKey == "" {
		fatal(logger, "flags", fmt.Errorf("--workerd-auth=jwt needs --agent-signing-key"))
	}
	if agentSigner != nil {
		signer, pubKeys := agentSigner, agentPubKeys
		if err := controller.IndexPodIP(context.Background(), mgr.GetFieldIndexer()); err != nil {
			fatal(logger, "pod IP index", err)
		}
		controller.RegisterAgentAuthMetrics()
		injectCreds = &controller.PerSandboxCredentials{
			Pods:   mgr.GetClient(),
			Signer: signer,
			Legacy: agentToken,
			Caller: "inject",
		}
		pubNamespaces := []string{poolNamespace}
		if workerdAuth == "jwt" && workerdReplicas > 0 && workerdNamespace != poolNamespace {
			pubNamespaces = append(pubNamespaces, workerdNamespace)
		}
		if err := mgr.Add(&controller.AgentPubKeyPublisher{
			Client:     mgr.GetClient(),
			Reader:     mgr.GetAPIReader(),
			Namespaces: pubNamespaces,
			Keys:       pubKeys,
			Logger:     logger,
		}); err != nil {
			fatal(logger, "agent public-key publisher", err)
		}
		logger.Info("per-sandbox agent tokens enabled", "kid", signer.KeyID(), "publishedKeys", len(pubKeys), "legacyFallback", agentToken != "")
	}

	reconciler := &controller.Reconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Claimer: &controller.SandboxClaimer{
			Client:        mgr.GetClient(),
			PoolNamespace: poolNamespace,
		},
		Probe:    controller.NewHTTPAgentProbe(agentToken),
		Injector: controller.NewHTTPInjector(injectCreds),
		Services: &controller.K8sServiceManager{Client: mgr.GetClient(), AppPort: 8080},
		Router:   controller.DeterministicRouter{Domain: domain, Scheme: urlScheme, Port: urlPort},
		Meter:    meterSink,

		Backends:     backends,
		LaneBackends: laneMap,
	}
	// Without --source-config only served (http) references work; an s3://
	// reference then fails the inject with a clear error instead of reaching
	// the agent as an unfetchable URL.
	reconciler.Sources = tarball.PassthroughResolver{}
	if sourceConfig != "" {
		tcfg, err := config.LoadTarball(sourceConfig)
		if err != nil {
			fatal(logger, "source config", err)
		}
		sources, err := tarball.NewResolver(tcfg)
		if err != nil {
			fatal(logger, "source resolver", err)
		}
		reconciler.Sources = sources
		logger.Info("source references resolved by tarball backend", "backend", tcfg.Backend)
	}
	if validateImages {
		reconciler.Gate = &controller.ConfigMapTemplateGate{
			Client:    mgr.GetClient(),
			Namespace: poolNamespace,
			Strict:    strictValidation,
		}
		if strictValidation {
			logger.Info("BYO template validation in STRICT mode: unvalidated or content-changed slots are denied")
		}
	}
	// Fast lane: wire the workerd loader client only when replicas are
	// configured. Otherwise the default DummyFastLaneDeployer rejects
	// workerd apps with a clear "not configured" error.
	if workerdReplicas > 0 {
		svc, ns := workerdService, workerdNamespace
		var workerdCreds func(idx int, act string) (string, error)
		if workerdAuth == "jwt" {
			workerdCreds = func(idx int, act string) (string, error) {
				return agentSigner.Mint(sandboxauth.WorkerdAudience(ns, fmt.Sprintf("%s-%d", svc, idx)), act, sandboxauth.MaxTTL)
			}
		}
		reconciler.FastLane = controller.WorkerdFastLane{
			Client: &workerd.Client{
				Replicas:    workerdReplicas,
				ControlPort: workerdControlPort,
				Token:       agentToken,
				Creds:       workerdCreds,
				ReplicaHost: func(idx int) string {
					// StatefulSet stable per-pod DNS:
					// <svc>-<idx>.<svc>.<ns>.svc.cluster.local
					return fmt.Sprintf("%s-%d.%s.%s.svc.cluster.local", svc, idx, svc, ns)
				},
			},
		}
		reconciler.FastLaneResync = workerdResync
		logger.Info("workerd fast lane enabled", "replicas", workerdReplicas, "service", svc, "resyncInterval", workerdResync)
	}
	if appHealthEnabled {
		if err := appHealth.Validate(); err != nil {
			fatal(logger, "flags", err)
		}
		reconciler.Health = controller.NewHealthMonitor(appHealth)
		if appHealthBuiltin {
			creds := injectCreds
			if pc, ok := creds.(*controller.PerSandboxCredentials); ok {
				c := *pc
				c.Caller = "health"
				creds = &c
			}
			reconciler.AgentStatus = controller.HTTPAgentStatus{Creds: creds}
			logger.Info("health checks of agent-sandbox apps enabled")
		}
	} else if appHealthBuiltin {
		fatal(logger, "flags", fmt.Errorf("--app-health-builtin needs --app-health"))
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		fatal(logger, "reconciler setup", err)
	}
	if jobsEnabled {
		gk := vibedv1.GroupVersion.WithKind("VibedJob").GroupKind()
		if _, err := mgr.GetRESTMapper().RESTMapping(gk, vibedv1.GroupVersion.Version); err != nil {
			fatal(logger, "jobs", fmt.Errorf("--jobs needs the VibedJob CRD; install it with kubectl apply -f deploy/helm/vibed/crds/vibed.dev_vibedjobs.yaml: %w", err))
		}
		jobs := &controller.JobReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), RuntimeClass: jobRuntimeClass,
			NetworkPolicies: jobNetworkPolicies, AllowedServices: jobAllowedServices, HTTPProxy: jobHTTPProxy,
			Services: mgr.GetAPIReader()}
		if len(jobNodeSelector) > 0 {
			jobs.NodeSelector = map[string]string{}
			for _, kv := range jobNodeSelector {
				k, v, ok := strings.Cut(kv, "=")
				if !ok || k == "" {
					fatal(logger, "flags", fmt.Errorf("--job-node-selector %q: want key=value", kv))
				}
				jobs.NodeSelector[k] = v
			}
		}
		if jobTolerations != "" {
			if err := json.Unmarshal([]byte(jobTolerations), &jobs.Tolerations); err != nil {
				fatal(logger, "flags", fmt.Errorf("--job-tolerations: %w", err))
			}
		}
		if err := jobs.SetupJobsWithManager(mgr); err != nil {
			fatal(logger, "job controller setup", err)
		}
		logger.Info("jobs enabled", "runtimeClass", jobRuntimeClass)
	}

	// Periodically validate the base image backing each warm-pool slot (BYO
	// base-image feature) and persist results for the claim-path gate. Runs
	// after the cache syncs; an initial pass happens immediately. Skipped when
	// --validate-images=false (trusted/air-gapped installs).
	if validateImages {
		templatevalidate.RegisterMetrics()
		validator := &templatevalidate.Validator{
			Client:    mgr.GetClient(),
			Namespace: poolNamespace,
			Probe:     templatevalidate.HTTPInfoProbe{},
		}
		if err := mgr.Add(manager.RunnableFunc(func(ctx context.Context) error {
			// Re-validate as soon as a warm-pool pod becomes Ready, so a fresh
			// install (or a rolled pool) is usable without waiting for the
			// timer. The buffered channel coalesces a burst of pods becoming
			// Ready into one extra pass; the ticker stays as a backstop.
			trigger := make(chan struct{}, 1)
			poke := func() {
				select {
				case trigger <- struct{}{}:
				default:
				}
			}
			if inf, err := mgr.GetCache().GetInformer(ctx, &corev1.Pod{}); err != nil {
				logger.Warn("warm-pool pod informer unavailable; validating on the timer only", "error", err)
			} else if _, err := inf.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
				AddFunc: func(obj any) {
					if templatevalidate.WarmPodBecameReady(nil, obj) {
						poke()
					}
				},
				UpdateFunc: func(oldObj, newObj any) {
					if templatevalidate.WarmPodBecameReady(oldObj, newObj) {
						poke()
					}
				},
			}); err != nil {
				logger.Warn("watching warm-pool pods failed; validating on the timer only", "error", err)
			}

			// A pass that leaves a slot pending (agent still starting) is
			// retried soon rather than at the next tick.
			const pendingRetry = 10 * time.Second
			retry := time.NewTimer(0)
			if !retry.Stop() {
				<-retry.C
			}
			pass := func() {
				if runValidation(ctx, validator, logger) {
					retry.Reset(pendingRetry)
				}
			}
			pass()
			t := time.NewTicker(2 * time.Minute)
			defer t.Stop()
			defer retry.Stop()
			for {
				select {
				case <-ctx.Done():
					return nil
				case <-t.C:
				case <-trigger:
				case <-retry.C:
				}
				pass()
			}
		})); err != nil {
			fatal(logger, "add image validator", err)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		fatal(logger, "add healthz", err)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		fatal(logger, "add readyz", err)
	}

	ctx := ctrl.SetupSignalHandler()
	log.FromContext(ctx).Info("starting vibed-controller", "metrics", metricsAddr, "probes", probeAddr, "leader-elect", enableLeaderElection)
	if err := mgr.Start(ctx); err != nil {
		fatal(logger, "manager run", err)
	}
}

// runValidation validates every warm-pool image once and persists the results
// for the claim-path gate. Logs (never fatal) — a transient validation error
// must not take the controller down.
func upgradeInstalledCRDs(cfg *rest.Config, logger *slog.Logger) {
	want, err := crdupgrade.Load(crds.FS)
	if err != nil {
		fatal(logger, "embedded CRDs", err) // a build defect, not a cluster state
	}
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		logger.Error("CRD upgrade skipped: client", "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, _ = crdupgrade.Upgrade(ctx, c, want, logger)
}

// It reports whether any slot is still pending, so the caller can retry soon.
func runValidation(ctx context.Context, v *templatevalidate.Validator, logger *slog.Logger) (anyPending bool) {
	results, err := v.ValidateAll(ctx)
	if err != nil {
		logger.Warn("template image validation failed", "error", err)
		return false
	}
	for _, r := range results {
		switch {
		case r.Valid:
		case r.Pending:
			anyPending = true
			logger.Info("template image validation pending", "template", r.Template, "image", r.Image, "reason", r.Reason)
		default:
			logger.Warn("template image invalid", "template", r.Template, "image", r.Image, "reason", r.Reason)
		}
	}
	templatevalidate.RecordResults(results)
	if err := v.Persist(ctx, results); err != nil {
		logger.Warn("persisting template validation results failed", "error", err)
	}
	return anyPending
}

func fatal(logger *slog.Logger, what string, err error) {
	logger.Error(fmt.Sprintf("%s failed", what), "error", err)
	_ = context.Background()
	os.Exit(1)
}

// loadAgentSigningKeys resolves the current (and optional next) signing key
// and returns the signer plus the public keys sandboxes must accept: current
// first, then next.
func loadAgentSigningKeys(ctx context.Context, current, next string) (*sandboxauth.Signer, []ed25519.PublicKey, error) {
	load := func(ref string) (ed25519.PrivateKey, error) {
		pemText, err := config.ResolveSecretContext(ctx, ref)
		if err != nil {
			return nil, err
		}
		return sandboxauth.ParsePrivateKeyPEM([]byte(pemText))
	}
	key, err := load(current)
	if err != nil {
		return nil, nil, fmt.Errorf("--agent-signing-key: %w", err)
	}
	signer, err := sandboxauth.NewSigner(key)
	if err != nil {
		return nil, nil, err
	}
	pubs := []ed25519.PublicKey{signer.PublicKey()}
	if next != "" {
		nk, err := load(next)
		if err != nil {
			return nil, nil, fmt.Errorf("--agent-signing-key-next: %w", err)
		}
		if np := nk.Public().(ed25519.PublicKey); !np.Equal(signer.PublicKey()) {
			pubs = append(pubs, np)
		}
	}
	return signer, pubs, nil
}
