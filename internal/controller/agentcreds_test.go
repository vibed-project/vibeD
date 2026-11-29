package controller

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/runneragent"
	"github.com/vibed-project/vibeD/internal/sandboxauth"
	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

const credsNS = "vibed-apps"

func credsSigner(t *testing.T) *sandboxauth.Signer {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := sandboxauth.NewSigner(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

type podOpt func(*corev1.Pod)

func jwtPod(p *corev1.Pod) {
	p.Annotations = map[string]string{AgentAuthAnnotation: AgentAuthJWTv1}
	p.Spec.Containers = []corev1.Container{{Name: "runtime", Env: []corev1.EnvVar{{Name: AgentAuthEnv, Value: "jwt"}}}}
}

// propagatedOnly is what agent-sandbox produces when it recreates a pod from a
// pre-upgrade Sandbox spec after the template changed: the NEW template's
// annotation on a pod whose spec (and agent) is still legacy.
func propagatedOnly(p *corev1.Pod) {
	p.Annotations = map[string]string{AgentAuthAnnotation: AgentAuthJWTv1}
	p.Spec.Containers = []corev1.Container{{Name: "runtime", Env: []corev1.EnvVar{{Name: "VIBED_AGENT_TOKEN_FILE", Value: "/run/vibed-agent/token"}}}}
}
func terminating(p *corev1.Pod) {
	now := metav1.Now()
	p.DeletionTimestamp = &now
	p.Finalizers = []string{"test/hold"}
}
func phase(ph corev1.PodPhase) podOpt { return func(p *corev1.Pod) { p.Status.Phase = ph } }

func sandboxPod(name, uid, ip, sandbox string, opts ...podOpt) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: credsNS, Name: name, UID: types.UID(uid),
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "agents.x-k8s.io/v1alpha1", Kind: "Sandbox", Name: sandbox, UID: "s-" + types.UID(uid)}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip},
	}
	for _, o := range opts {
		o(p)
	}
	return p
}

func podReader(t *testing.T, pods ...*corev1.Pod) client.Reader {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	b := fake.NewClientBuilder().WithScheme(s).WithIndex(&corev1.Pod{}, PodIPIndex, PodIPIndexFunc)
	for _, p := range pods {
		b = b.WithObjects(p)
	}
	return b.Build()
}

func credsApp(sandbox string) *vibedv1.VibedApp {
	return &vibedv1.VibedApp{
		ObjectMeta: metav1.ObjectMeta{Namespace: credsNS, Name: "notes"},
		Status:     vibedv1.VibedAppStatus{SandboxRef: sandbox},
	}
}

func TestPerSandboxCredentials(t *testing.T) {
	RegisterAgentAuthMetrics()
	ctx := context.Background()
	s := credsSigner(t)

	t.Run("jwt pod gets a token bound to its UID and the action", func(t *testing.T) {
		c := &PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.5", "sb-a", jwtPod)), Signer: s, Legacy: "shared", Caller: "inject"}
		tok, err := c.BearerFor(ctx, credsApp("sb-a"), "10.0.0.5:9000", sandboxauth.ActInject)
		if err != nil {
			t.Fatal(err)
		}
		if tok == "shared" {
			t.Fatal("jwt pod got the shared token")
		}
		if err := sandboxauth.NewVerifier("uid-a", s.PublicKey()).Verify(tok, sandboxauth.ActInject); err != nil {
			t.Fatalf("token does not verify at its own pod: %v", err)
		}
		if err := sandboxauth.NewVerifier("uid-b", s.PublicKey()).Verify(tok, sandboxauth.ActInject); !errors.Is(err, sandboxauth.ErrAudience) {
			t.Fatalf("token accepted by another pod: %v", err)
		}
	})

	t.Run("pre-jwt pod gets the legacy token and is counted", func(t *testing.T) {
		before := testutil.ToFloat64(legacyAuthTotal.WithLabelValues("inject"))
		c := &PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.5", "sb-a")), Signer: s, Legacy: "shared", Caller: "inject"}
		tok, err := c.BearerFor(ctx, credsApp("sb-a"), "10.0.0.5:9000", sandboxauth.ActInject)
		if err != nil || tok != "shared" {
			t.Fatalf("got (%q, %v), want shared token", tok, err)
		}
		if got := testutil.ToFloat64(legacyAuthTotal.WithLabelValues("inject")); got != before+1 {
			t.Errorf("legacy counter = %v, want %v", got, before+1)
		}
	})

	t.Run("annotation propagated onto a legacy pod: the spec decides, legacy token", func(t *testing.T) {
		c := &PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.5", "sb-a", propagatedOnly)), Signer: s, Legacy: "shared", Caller: "inject"}
		tok, err := c.BearerFor(ctx, credsApp("sb-a"), "10.0.0.5:9000", sandboxauth.ActInject)
		if err != nil || tok != "shared" {
			t.Fatalf("got (%q, %v), want the legacy token for a legacy agent", tok, err)
		}
	})

	refusals := []struct {
		name string
		c    *PerSandboxCredentials
		app  *vibedv1.VibedApp
		want error
	}{
		{"jwt pod but no signing key: never fall back to the shared token",
			&PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.5", "sb-a", jwtPod)), Legacy: "shared"}, credsApp("sb-a"), nil},
		{"pre-jwt pod and no legacy token",
			&PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.5", "sb-a")), Signer: s}, credsApp("sb-a"), nil},
		{"nothing at that IP",
			&PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.6", "sb-a", jwtPod)), Signer: s}, credsApp("sb-a"), ErrAgentPodUnknown},
		{"pod at that IP belongs to another sandbox",
			&PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-x", "10.0.0.5", "sb-other", jwtPod)), Signer: s}, credsApp("sb-a"), ErrAgentPodUnknown},
		{"only a terminating pod at that IP",
			&PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.5", "sb-a", jwtPod, terminating)), Signer: s}, credsApp("sb-a"), ErrAgentPodUnknown},
		{"only a finished pod at that IP",
			&PerSandboxCredentials{Pods: podReader(t, sandboxPod("p", "uid-a", "10.0.0.5", "sb-a", jwtPod, phase(corev1.PodSucceeded))), Signer: s}, credsApp("sb-a"), ErrAgentPodUnknown},
		{"two live pods claim the IP",
			&PerSandboxCredentials{Pods: podReader(t, sandboxPod("p1", "uid-a", "10.0.0.5", "sb-a", jwtPod), sandboxPod("p2", "uid-b", "10.0.0.5", "sb-a", jwtPod)), Signer: s}, credsApp("sb-a"), ErrAgentPodUnknown},
		{"pod in another namespace",
			&PerSandboxCredentials{Pods: podReader(t, func() *corev1.Pod {
				p := sandboxPod("p", "uid-a", "10.0.0.5", "sb-a", jwtPod)
				p.Namespace = "elsewhere"
				return p
			}()), Signer: s}, credsApp("sb-a"), ErrAgentPodUnknown},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			tok, err := tc.c.BearerFor(ctx, tc.app, "10.0.0.5:9000", sandboxauth.ActInject)
			if err == nil {
				t.Fatalf("got token %q, want refusal", tok)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("a terminating predecessor at the same IP is skipped", func(t *testing.T) {
		c := &PerSandboxCredentials{Pods: podReader(t,
			sandboxPod("old", "uid-old", "10.0.0.5", "sb-a", jwtPod, terminating),
			sandboxPod("new", "uid-new", "10.0.0.5", "sb-a", jwtPod),
		), Signer: s}
		tok, err := c.BearerFor(ctx, credsApp("sb-a"), "10.0.0.5:9000", sandboxauth.ActInject)
		if err != nil {
			t.Fatal(err)
		}
		if err := sandboxauth.NewVerifier("uid-new", s.PublicKey()).Verify(tok, sandboxauth.ActInject); err != nil {
			t.Fatalf("token not for the live pod: %v", err)
		}
	})
}

// End to end in process: the production injector + credentials against a real
// agent in jwt mode, listening on loopback with the fake pod at 127.0.0.1.
func TestHTTPInjector_JWTAgentEndToEnd(t *testing.T) {
	s := credsSigner(t)
	keyDir := t.TempDir()
	pemBytes, err := sandboxauth.MarshalPublicKeyPEM(s.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(keyDir, sandboxauth.KeyID(s.PublicKey())+".pem"), pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	startAgent := func(uid string) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		j, err := runneragent.NewJWTAuth(uid, keyDir, quiet)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go func() {
			_ = runneragent.New(runneragent.Config{ControlAddr: addr, Workdir: t.TempDir(), Verifier: j, Logger: quiet, StopGrace: time.Second}).Run(ctx)
		}()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if err := runneragent.NewClient("http://"+addr, "").Healthz(context.Background()); err == nil {
				return addr
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("agent at %s did not come up", addr)
		return ""
	}

	app := credsApp("sb-a")
	app.Spec.Source.TarballRef = "http://127.0.0.1:1/notes.v1.tar.gz" // unreachable: we only care about auth
	app.Spec.Runtime.Entrypoint = "true"

	inject := func(addr, cachedUID string, signer *sandboxauth.Signer) error {
		_, port, _ := net.SplitHostPort(addr)
		pod := sandboxPod("p", cachedUID, "127.0.0.1", "sb-a", jwtPod)
		inj := NewHTTPInjector(&PerSandboxCredentials{Pods: podReader(t, pod), Signer: signer, Legacy: "shared"})
		inj.Timeout = 10 * time.Second
		_, err := inj.Inject(context.Background(), "127.0.0.1:"+port, app)
		return err
	}
	is401 := func(err error) bool { return err != nil && strings.Contains(err.Error(), "("+strconv.Itoa(401)+")") }

	addr := startAgent("uid-a")
	// The source URL is unreachable, so success means "the agent accepted the
	// token and then failed to fetch": the error must come from the agent's
	// /inject handler, not from credential resolution or a 401.
	if err := inject(addr, "uid-a", s); err != nil && (is401(err) || !strings.Contains(err.Error(), "runner agent POST /inject")) {
		t.Fatalf("correct pod did not accept the controller's token: %v", err)
	}
	// The cache says the pod at this IP is uid-b, but the agent there is uid-a
	// (an IP reused by another sandbox): the token must not work.
	if err := inject(addr, "uid-b", s); !is401(err) {
		t.Fatalf("token minted for another pod was not rejected with 401: %v", err)
	}
	// A key the agent never published.
	if err := inject(addr, "uid-a", credsSigner(t)); !is401(err) {
		t.Fatalf("foreign signing key was not rejected with 401: %v", err)
	}
}
