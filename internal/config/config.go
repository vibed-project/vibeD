package config

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds the complete vibeD configuration.
type Config struct {
	Organization OrganizationConfig `yaml:"organization"`
	Server       ServerConfig       `yaml:"server"`
	Auth         AuthConfig         `yaml:"auth"`
	Deployment   DeploymentConfig   `yaml:"deployment"`
	Storage      StorageConfig      `yaml:"storage"`
	Registry     RegistryConfig     `yaml:"registry"`
	Store        StoreConfig        `yaml:"store"`
	Kubernetes   KubernetesConfig   `yaml:"kubernetes"`
	Limits       LimitsConfig       `yaml:"limits"`
	Quotas       QuotasConfig       `yaml:"quotas"`
	Audit        AuditConfig        `yaml:"audit"`
	GC           GCConfig           `yaml:"gc"`
	Tracing      TracingConfig      `yaml:"tracing"`
	Egress       EgressConfig       `yaml:"egress"`
	Jobs         JobsConfig         `yaml:"jobs"`
	Authz        AuthzConfig        `yaml:"authz"`
}

// JobsConfig controls VibedJobs, container images run to completion once
// (/v1/jobs). Off by default, and with no AllowedImages every image is refused.
type JobsConfig struct {
	Enabled bool `yaml:"enabled"`
	// AllowedImages are prefixes an image reference must start with, such as
	// "ghcr.io/acme/". End a registry or path with "/" so that it does not
	// also match a longer name.
	AllowedImages []string `yaml:"allowedImages"`
	// RequireDigest refuses image references not pinned by @sha256: digest.
	RequireDigest bool `yaml:"requireDigest"`
	// MaxActivePerOwner caps the jobs of one owner that have not finished.
	MaxActivePerOwner int `yaml:"maxActivePerOwner"`
	// MaxActiveDeadline caps spec.activeDeadline, and is the deadline of a job
	// that sets none. 0 means no cap.
	MaxActiveDeadline time.Duration `yaml:"maxActiveDeadline"`
	// DefaultResources fill a job's unset CPU and memory.
	DefaultResources JobResourcesConfig `yaml:"defaultResources"`
	// MaxResources caps a job's CPU and memory.
	MaxResources JobResourcesConfig `yaml:"maxResources"`
	// AllowedServices are the in-cluster Services a job may be allowed to reach
	// (egress.allowed_services), each as "namespace/service:port". Empty
	// refuses every one. vibed-controller checks the same list again
	// (--job-allowed-service).
	AllowedServices []string `yaml:"allowedServices"`
	// Egress is how job Pods' network access is limited, for
	// /v1/capabilities: JobEgressAllowlist, JobEgressPublic or JobEgressOpen.
	// The chart sets it from networkPolicy and egressControl. Empty is open.
	Egress string `yaml:"egress"`
	// RuntimeClass is the RuntimeClass vibed-controller runs job Pods with
	// (--job-runtime-class); /v1/capabilities reports isolation from it.
	RuntimeClass string `yaml:"runtimeClass"`
	// MaxLogBytes caps one /v1/jobs/{id}/logs response.
	MaxLogBytes int64 `yaml:"maxLogBytes"`
}

// Values of JobsConfig.Egress.
const (
	// JobEgressAllowlist: a job reaches only what it declared and was allowed.
	JobEgressAllowlist = "allowlist"
	// JobEgressPublic: a job also reaches the public internet.
	JobEgressPublic = "public"
	// JobEgressOpen: nothing limits a job's network access.
	JobEgressOpen = "open"
)

// JobResourcesConfig is a CPU and memory pair in Kubernetes quantity syntax.
type JobResourcesConfig struct {
	CPU    string `yaml:"cpu"`
	Memory string `yaml:"memory"`
}

// EgressConfig is the deploy-side view of egress control: what the deploy API
// accepts. The egress gateway enforces the same rules again on every request.
type EgressConfig struct {
	Credentials EgressCredentialsConfig `yaml:"credentials"`
}

// EgressCredentialsConfig: whether deploys may declare egress credentials, and
// which secret references (valueFrom prefixes) they may use. Empty
// AllowedRefs refuses every credential.
type EgressCredentialsConfig struct {
	Enabled     bool     `yaml:"enabled"`
	AllowedRefs []string `yaml:"allowedRefs"`
}

// AuditConfig controls the governance audit trail. When FailClosed is true, a
// mutating action (deploy/delete/rollback/suspend) that vibeD cannot persist
// to the audit store is rejected — preferring availability loss over an
// untraceable change. Set false for development and clusters that prefer
// availability over compliance guarantees.
type AuditConfig struct {
	FailClosed bool `yaml:"failClosed"` // reject the action when the audit write fails
}

// QuotasConfig caps how many concurrent apps an owner / department may deploy
// (enterprise governance). Disabled by default; a new deploy is hard-gated
// when it would exceed either ceiling. Counts are over live VibedApps (by the
// vibed.dev/owner and vibed.dev/department labels); redeploys of an existing
// app don't count. A limit of 0 means "unlimited" for that axis.
type QuotasConfig struct {
	Enabled              bool           `yaml:"enabled"`
	MaxAppsPerOwner      int            `yaml:"maxAppsPerOwner"`      // per-user ceiling (0 = unlimited)
	MaxAppsPerDepartment int            `yaml:"maxAppsPerDepartment"` // per-department aggregate ceiling (0 = unlimited)
	PerDepartment        map[string]int `yaml:"perDepartment"`        // override the department ceiling by department name
}

// TracingConfig configures OpenTelemetry distributed tracing.
type TracingConfig struct {
	Enabled    bool    `yaml:"enabled"`    // Enable tracing (default: false)
	Endpoint   string  `yaml:"endpoint"`   // OTLP gRPC endpoint (e.g. "http://jaeger:4317"); empty = stdout
	SampleRate float64 `yaml:"sampleRate"` // Sampling rate 0.0–1.0 (default: 1.0)
}

// OrganizationConfig holds the organization identity.
type OrganizationConfig struct {
	Name string `yaml:"name"` // Organization display name (e.g. "Acme Corp")
}

// LimitsConfig defines resource limits for MCP tool inputs.
type LimitsConfig struct {
	MaxTotalFileSize int `yaml:"maxTotalFileSize"` // Max total file content size in bytes (default: 50MB)
	MaxFileCount     int `yaml:"maxFileCount"`     // Max number of files per deploy/update (default: 500)
	MaxLogLines      int `yaml:"maxLogLines"`      // Max log lines per request (default: 10000)
	// MaxConcurrentLogStreamsPerUser caps simultaneous /v1/logs SSE streams a
	// single authenticated user may hold open. <=0 falls back to a safe server
	// default (not unlimited): one user opening hundreds of streams is a
	// trivial memory-exhaustion DoS.
	MaxConcurrentLogStreamsPerUser int `yaml:"maxConcurrentLogStreamsPerUser"`
	// MaxConcurrentLogStreamsGlobal caps simultaneous /v1/logs SSE streams
	// across all users, so many users can't collectively exhaust controller
	// memory while each stays under the per-user cap. <=0 falls back to a safe
	// server default.
	MaxConcurrentLogStreamsGlobal int `yaml:"maxConcurrentLogStreamsGlobal"`
}

// AuthConfig holds authentication and TLS settings.
type AuthConfig struct {
	Enabled bool         `yaml:"enabled"`
	Mode    string       `yaml:"mode"` // "apikey", "oauth", or "oidc" (+ modes registered by out-of-tree providers)
	APIKeys []APIKeyConf `yaml:"apiKeys"`
	OIDC    OIDCConfig   `yaml:"oidc"`
	TLS     TLSConf      `yaml:"tls"`
	// TrustedProxies is a list of CIDRs (e.g. "10.0.0.0/8") for the "oauth"
	// passthrough mode. The X-Forwarded-User identity header is trusted ONLY when
	// the request's source IP falls within one of these CIDRs. If empty, the
	// header is not trusted (every request maps to a generic identity), so a
	// direct client cannot spoof a user by setting the header. Ignored by the
	// apikey/oidc modes.
	TrustedProxies []string `yaml:"trustedProxies,omitempty"`

	// IdentityCacheTTL caps how long a resolved user identity (role, status,
	// department) — and, for OIDC, an unchanged-claims sync fingerprint — may
	// be served from the in-memory cache before the user store is consulted
	// again. It is therefore the propagation bound for account changes: a
	// suspension or role edit takes effect within at most this TTL on a warm
	// cache. <=0 disables caching; every request then hits the user store
	// exactly once (identity is still resolved once per request, not once per
	// middleware). Default: 30s.
	IdentityCacheTTL time.Duration `yaml:"identityCacheTTL,omitempty"`

	// DevInsecure must be set to true to run with auth disabled
	// (enabled=false) on a non-loopback bind. Without it the server refuses to
	// start in that configuration, because auth-disabled mode treats every
	// request as admin and a non-loopback bind would expose the full admin API
	// unauthenticated to the network. Intended only for trusted/network-isolated
	// environments (local dev, or an in-cluster bind fronted by NetworkPolicy).
	DevInsecure bool `yaml:"devInsecure,omitempty"`
	// Options is a generic bag read by out-of-tree auth providers. Core providers
	// (apikey/oauth/oidc) ignore it, so a new mode needs no field added to this
	// struct.
	Options map[string]string `yaml:"options,omitempty"`
	// Hived accepts tokens that a hiveD Keeper signed, next to the tokens of
	// Mode (or alone, with mode "hived"). Off while Hives is empty.
	Hived HivedAuthConfig `yaml:"hived,omitempty"`
	// SPIFFE gives the API server a workload identity: an mTLS listener for
	// services with X.509-SVIDs, and JWT-SVIDs as bearer tokens. Off while
	// TrustDomain is empty.
	SPIFFE SPIFFEConfig `yaml:"spiffe,omitempty"`
}

// SPIFFEConfig configures SPIFFE workload identity (vibeD ADR-0003, A.2).
// The SVIDs and trust bundles come from the SPIFFE Workload API.
type SPIFFEConfig struct {
	// TrustDomain is the trust domain of the API server and of every allowed
	// peer, such as "example.org".
	TrustDomain string `yaml:"trustDomain,omitempty"`
	// WorkloadAPIAddr is the Workload API socket, such as
	// "unix:///spiffe-workload-api/spire-agent.sock". Empty: the
	// SPIFFE_ENDPOINT_SOCKET environment variable.
	WorkloadAPIAddr string `yaml:"workloadAPIAddr,omitempty"`
	// MTLS is a second listener that serves the API over mTLS with the
	// server's X.509-SVID to the listed peers only.
	MTLS SPIFFEMTLSConfig `yaml:"mtls,omitempty"`
	// JWT accepts JWT-SVIDs as bearer tokens.
	JWT SPIFFEJWTConfig `yaml:"jwt,omitempty"`
}

// Enabled reports whether SPIFFE is configured.
func (s SPIFFEConfig) Enabled() bool { return s.TrustDomain != "" }

// SPIFFEMTLSConfig is the mTLS listener.
type SPIFFEMTLSConfig struct {
	// Addr is the listener's address, such as ":8443". Empty: no listener.
	Addr string `yaml:"addr,omitempty"`
	// AllowedIDs are the SPIFFE IDs that may connect.
	AllowedIDs []string `yaml:"allowedIDs,omitempty"`
}

// SPIFFEJWTConfig accepts JWT-SVIDs.
type SPIFFEJWTConfig struct {
	// Audience is the aud a JWT-SVID must carry. Empty: JWT-SVIDs are not
	// accepted.
	Audience string `yaml:"audience,omitempty"`
	// Allowed are the SPIFFE IDs whose JWT-SVIDs are accepted, each with its
	// role. The SPIFFE ID is the caller's user ID.
	Allowed []SPIFFEPrincipal `yaml:"allowed,omitempty"`
}

// SPIFFEPrincipal is a service allowed to authenticate with a JWT-SVID.
type SPIFFEPrincipal struct {
	ID   string `yaml:"id"`
	Role string `yaml:"role,omitempty"` // "user" (default) or "admin"
}

// HivedAuthConfig trusts the Keepers of the listed hives. Their tokens are
// PASETO v4.public, verified offline against the hive's public keys.
type HivedAuthConfig struct {
	// Audience is the aud claim a token must carry. Default "vibed".
	Audience string      `yaml:"audience,omitempty"`
	Hives    []HivedHive `yaml:"hives,omitempty"`
}

// Enabled reports whether any hive is trusted.
func (h HivedAuthConfig) Enabled() bool { return len(h.Hives) > 0 }

// HivedHive is one trusted hive and where its Keeper's public keys come from.
// At least one of Keys and KeysURL is needed; both may be set.
type HivedHive struct {
	// Name is the hive's name, the hive claim of its tokens.
	Name string `yaml:"name"`
	// Keys are the Keeper's Ed25519 public keys, hex. During a rotation list
	// the new key and the previous one.
	Keys []string `yaml:"keys,omitempty"`
	// KeysURL is the Keeper's key set, /.well-known/hived-keys.json. It is
	// read at startup and every KeysRefresh; a failed read keeps the keys read
	// last.
	KeysURL string `yaml:"keysURL,omitempty"`
	// KeysRefresh is how often KeysURL is read again. Default 5m.
	KeysRefresh time.Duration `yaml:"keysRefresh,omitempty"`
}

// OIDCConfig configures OIDC (OpenID Connect) authentication.
type OIDCConfig struct {
	Issuer          string   `yaml:"issuer"`          // OIDC issuer URL (e.g. "https://keycloak.example.com/realms/vibed")
	Audience        string   `yaml:"audience"`        // Expected audience claim (e.g. "vibed")
	UsernameClaim   string   `yaml:"usernameClaim"`   // JWT claim for username (default: "preferred_username")
	EmailClaim      string   `yaml:"emailClaim"`      // JWT claim for email (default: "email")
	RoleClaim       string   `yaml:"roleClaim"`       // JWT claim path for roles (default: "realm_access.roles")
	AdminRole       string   `yaml:"adminRole"`       // Role value that maps to vibeD admin (default: "vibed-admin")
	DepartmentClaim string   `yaml:"departmentClaim"` // JWT claim for department name (e.g. "department")
	Scopes          []string `yaml:"scopes"`          // Scopes to advertise (default: ["openid", "profile"])
}

// APIKeyConf represents a configured API key with optional per-user storage.
type APIKeyConf struct {
	Key        string   `yaml:"key"`                  // Token value or "env:VAR_NAME"
	Name       string   `yaml:"name"`                 // Human-readable name (used as UserID)
	Scopes     []string `yaml:"scopes"`               // Allowed scopes (empty = all)
	Role       string   `yaml:"role,omitempty"`       // "admin" or "user" (default: "user")
	Department string   `yaml:"department,omitempty"` // Auto-assign to this department on provisioning
}

// TLSConf holds TLS certificate configuration.
type TLSConf struct {
	Enabled  bool   `yaml:"enabled"`
	CertFile string `yaml:"certFile"` // Path to TLS certificate
	KeyFile  string `yaml:"keyFile"`  // Path to TLS private key
	AutoTLS  bool   `yaml:"autoTLS"`  // Auto-generate self-signed cert for dev
}

type ServerConfig struct {
	Transport string          `yaml:"transport"` // "stdio", "http", or "both"
	HTTPAddr  string          `yaml:"httpAddr"`
	BaseURL   string          `yaml:"baseURL"`   // public-facing base URL for link generation, e.g. "http://localhost:8080"
	LogFormat string          `yaml:"logFormat"` // "text" (default) or "json"
	LogLevel  string          `yaml:"logLevel"`  // "debug", "info" (default), "warn", "error"
	RateLimit RateLimitConfig `yaml:"rateLimit"`
}

// RateLimitConfig configures HTTP rate limiting per client.
type RateLimitConfig struct {
	Enabled           bool    `yaml:"enabled"`           // Enable rate limiting (default: false)
	RequestsPerSecond float64 `yaml:"requestsPerSecond"` // Steady-state rate per client (default: 10)
	Burst             int     `yaml:"burst"`             // Max burst size per client (default: 20)
	// WriteRequestsPerSecond / WriteBurst bound expensive mutating verbs
	// (deploy/create/update/delete) with a stricter per-client budget than
	// reads, so a single user can't flood the deploy path. <=0 falls back to a
	// safe default (1 rps / burst 5).
	WriteRequestsPerSecond float64 `yaml:"writeRequestsPerSecond"`
	WriteBurst             int     `yaml:"writeBurst"`
}

type DeploymentConfig struct {
	PreferredTarget string `yaml:"preferredTarget"` // "auto" or "kubernetes"
	Namespace       string `yaml:"namespace"`
	// AppsNamespace is where the /v1 path creates VibedApp CRs. It must match
	// the namespace the warm pools (SandboxTemplate/SandboxWarmPool) live in,
	// because agent-sandbox requires a SandboxClaim to be co-located with its
	// SandboxTemplate. Defaults to "vibed-apps".
	AppsNamespace string        `yaml:"appsNamespace"`
	ReadyTimeout  time.Duration `yaml:"readyTimeout"` // how long deployers wait for a workload to become Ready before failing the deploy
}

type StorageConfig struct {
	// Tarball configures the source-blob store for the /v1/deploy path — how
	// the uploaded source tarball is persisted so vibed-agent can pull it.
	Tarball TarballConfig `yaml:"tarball"`
}

// TarballConfig selects how /v1/deploy persists the uploaded source tarball
// so vibed-agent can pull it. "served" (default) keeps the blob on vibeD's
// own volume and serves it over an authenticated in-cluster URL — no extra
// infra. "s3" streams to S3 (or an S3-compatible store) and hands the agent a pre-signed URL.
type TarballConfig struct {
	Backend string              `yaml:"backend"` // "served" (default) | "s3"
	Served  ServedTarballConfig `yaml:"served"`
	S3      S3TarballConfig     `yaml:"s3"`
}

type ServedTarballConfig struct {
	// BasePath is the directory tarballs are written to (should be a PVC).
	BasePath string `yaml:"basePath"`
	// PublicBaseURL is the in-cluster base the agent dials, e.g.
	// "http://vibed.vibed-system.svc.cluster.local:8080". The store appends
	// /internal/sources/<id>.tar.gz.
	PublicBaseURL string `yaml:"publicBaseURL"`
}

type S3TarballConfig struct {
	// Endpoint of an S3-compatible service (SeaweedFS, Ceph RGW, Garage,
	// SeaweedFS, Cloudflare R2, ...). Empty means AWS S3.
	Endpoint string `yaml:"endpoint"`
	// UsePathStyle addresses objects as <endpoint>/<bucket>/<key> instead of
	// <bucket>.<endpoint>/<key>. Unset means: path-style when Endpoint is set
	// (what most S3-compatible services expect), virtual-hosted on AWS.
	UsePathStyle *bool  `yaml:"usePathStyle"`
	Bucket       string `yaml:"bucket"`
	Region       string `yaml:"region"`
	AccessKey    string `yaml:"accessKey"`
	SecretKey    string `yaml:"secretKey"`
	PresignTTL   string `yaml:"presignTTL"` // GET URL validity (default "15m")
}

type RegistryConfig struct {
	Enabled  bool   `yaml:"enabled"`
	URL      string `yaml:"url"`
	Insecure bool   `yaml:"insecure"` // Use HTTP instead of HTTPS for the registry
}

type StoreConfig struct {
	// Backend: "sqlite" (default, recommended — scales per-row), "memory", or
	// "configmap" (small/dev deployments only; all artifacts share one ConfigMap
	// bounded by etcd's ~1MB object ceiling — see internal/store/configmap.go).
	Backend   string          `yaml:"backend"`
	ConfigMap ConfigMapConfig `yaml:"configmap"`
	SQLite    SQLiteConfig    `yaml:"sqlite"`
	// Options is a generic bag passed verbatim to the store backend factory.
	// Core backends ignore it; an out-of-tree backend reads its own settings from
	// here (a DSN, pool size, …) so adding a backend needs no change to this
	// struct.
	Options map[string]string `yaml:"options,omitempty"`
}

// SQLiteConfig configures the SQLite artifact store.
type SQLiteConfig struct {
	Path string `yaml:"path"` // Database file path (e.g. "/data/vibed.db")
}

type ConfigMapConfig struct {
	Name      string `yaml:"name"`
	Namespace string `yaml:"namespace"`
}

type KubernetesConfig struct {
	Kubeconfig string `yaml:"kubeconfig"`
	Context    string `yaml:"context"`
}

// GCConfig configures the resource garbage collector.
type GCConfig struct {
	Enabled  bool   `yaml:"enabled"`  // Enable garbage collection (default: true)
	Interval string `yaml:"interval"` // GC cycle interval (default: "1h")
	MaxAge   string `yaml:"maxAge"`   // Age threshold for orphaned resources (default: "24h")
	DryRun   bool   `yaml:"dryRun"`   // Log without deleting (default: false)
}

// Default returns a Config with sensible defaults.
func Default() *Config {
	return &Config{
		Server: ServerConfig{
			Transport: "stdio",
			HTTPAddr:  ":8080",
			LogFormat: "text",
			LogLevel:  "info",
			RateLimit: RateLimitConfig{
				RequestsPerSecond:      10,
				Burst:                  20,
				WriteRequestsPerSecond: 1,
				WriteBurst:             5,
			},
		},
		Auth: AuthConfig{
			IdentityCacheTTL: 30 * time.Second, // suspension/role-change propagation bound; 0 disables
		},
		Deployment: DeploymentConfig{
			PreferredTarget: "auto",
			Namespace:       "default",
			AppsNamespace:   "vibed-apps",
			ReadyTimeout:    10 * time.Minute, // generous; cold image pulls + Sandbox reconcile can be slow
		},
		Storage: StorageConfig{
			Tarball: TarballConfig{
				Backend: "served",
				Served: ServedTarballConfig{
					BasePath: "/data/vibed/sources",
				},
				S3: S3TarballConfig{
					PresignTTL: "15m",
				},
			},
		},
		Registry: RegistryConfig{
			Enabled: false,
		},
		Store: StoreConfig{
			Backend: "sqlite",
			ConfigMap: ConfigMapConfig{
				Name:      "vibed-artifacts",
				Namespace: "vibed-system",
			},
			SQLite: SQLiteConfig{
				Path: "/data/vibed.db",
			},
		},
		Limits: LimitsConfig{
			MaxTotalFileSize:               50 * 1024 * 1024, // 50 MB
			MaxFileCount:                   500,
			MaxLogLines:                    10000,
			MaxConcurrentLogStreamsPerUser: 10,
			MaxConcurrentLogStreamsGlobal:  100,
		},
		GC: GCConfig{
			Enabled:  true,
			Interval: "1h",
			MaxAge:   "24h",
			DryRun:   false,
		},
		Tracing: TracingConfig{
			SampleRate: 1.0,
		},
		Jobs: JobsConfig{
			MaxActivePerOwner: 20,
			MaxActiveDeadline: 24 * time.Hour,
			DefaultResources:  JobResourcesConfig{CPU: "500m", Memory: "256Mi"},
			MaxResources:      JobResourcesConfig{CPU: "4", Memory: "8Gi"},
			MaxLogBytes:       10 << 20,
		},
		Audit: AuditConfig{
			// Default fail-open: dev clusters and the default Helm install
			// don't have a persistent audit store wired, and we'd rather
			// degrade auditing than block deploys out of the box. Production
			// values.yaml flips this to true.
			FailClosed: false,
		},
	}
}

// Load reads configuration from the given file path, applies environment
// variable overrides, and returns the merged config.
func Load(path string) (*Config, error) {
	cfg := Default()

	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				return nil, fmt.Errorf("reading config file: %w", err)
			}
			// File doesn't exist, use defaults
		} else {
			if err := yaml.Unmarshal(data, cfg); err != nil {
				return nil, fmt.Errorf("parsing config file: %w", err)
			}
		}
	}

	applyEnvOverrides(cfg)

	if err := validate(cfg); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	return cfg, nil
}

// LoadTarball reads only storage.tarball from the vibeD config file at path,
// on top of the defaults. vibed-controller uses it to resolve stored source
// references with the same backend settings as the API server, without
// validating (or needing the secrets of) the server-only sections. Unlike
// Load, a missing file is an error.
func LoadTarball(path string) (TarballConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return TarballConfig{}, fmt.Errorf("reading config file: %w", err)
	}
	var doc struct {
		Storage StorageConfig `yaml:"storage"`
	}
	doc.Storage = Default().Storage
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return TarballConfig{}, fmt.Errorf("parsing config file: %w", err)
	}
	return doc.Storage.Tarball, nil
}

func applyEnvOverrides(cfg *Config) {
	if v := os.Getenv("VIBED_ORGANIZATION_NAME"); v != "" {
		cfg.Organization.Name = v
	}
	if v := os.Getenv("VIBED_SERVER_TRANSPORT"); v != "" {
		cfg.Server.Transport = v
	}
	if v := os.Getenv("VIBED_SERVER_HTTP_ADDR"); v != "" {
		cfg.Server.HTTPAddr = v
	}
	if v := os.Getenv("VIBED_SERVER_BASE_URL"); v != "" {
		cfg.Server.BaseURL = v
	}
	if v := os.Getenv("VIBED_LOG_FORMAT"); v != "" {
		cfg.Server.LogFormat = v
	}
	if v := os.Getenv("VIBED_LOG_LEVEL"); v != "" {
		cfg.Server.LogLevel = v
	}
	if v := os.Getenv("VIBED_DEPLOYMENT_PREFERRED_TARGET"); v != "" {
		cfg.Deployment.PreferredTarget = v
	}
	if v := os.Getenv("VIBED_DEPLOYMENT_NAMESPACE"); v != "" {
		cfg.Deployment.Namespace = v
	}
	if v := os.Getenv("VIBED_REGISTRY_ENABLED"); v != "" {
		cfg.Registry.Enabled, _ = strconv.ParseBool(v)
	}
	if v := os.Getenv("VIBED_REGISTRY_URL"); v != "" {
		cfg.Registry.URL = v
	}
	if v := os.Getenv("VIBED_STORE_BACKEND"); v != "" {
		cfg.Store.Backend = v
	}
	if v := os.Getenv("VIBED_STORE_SQLITE_PATH"); v != "" {
		cfg.Store.SQLite.Path = v
	}
	if v := os.Getenv("KUBECONFIG"); v != "" && cfg.Kubernetes.Kubeconfig == "" {
		cfg.Kubernetes.Kubeconfig = v
	}
	// Auth overrides
	if v := os.Getenv("VIBED_AUTH_ENABLED"); v != "" {
		cfg.Auth.Enabled, _ = strconv.ParseBool(v)
	}
	if v := os.Getenv("VIBED_AUTH_MODE"); v != "" {
		cfg.Auth.Mode = v
	}
	// Single API key via env var (appended to any YAML-configured keys)
	if v := os.Getenv("VIBED_AUTH_API_KEY"); v != "" {
		cfg.Auth.Enabled = true
		if cfg.Auth.Mode == "" {
			cfg.Auth.Mode = "apikey"
		}
		cfg.Auth.APIKeys = append(cfg.Auth.APIKeys, APIKeyConf{
			Key:  v,
			Name: "env-key",
		})
	}

	// OIDC overrides
	if v := os.Getenv("VIBED_AUTH_OIDC_ISSUER"); v != "" {
		cfg.Auth.OIDC.Issuer = v
	}
	if v := os.Getenv("VIBED_AUTH_OIDC_AUDIENCE"); v != "" {
		cfg.Auth.OIDC.Audience = v
	}
	if v := os.Getenv("VIBED_AUTH_OIDC_ADMIN_ROLE"); v != "" {
		cfg.Auth.OIDC.AdminRole = v
	}

	// TLS overrides
	if v := os.Getenv("VIBED_TLS_ENABLED"); v != "" {
		cfg.Auth.TLS.Enabled, _ = strconv.ParseBool(v)
	}
	if v := os.Getenv("VIBED_TLS_CERT_FILE"); v != "" {
		cfg.Auth.TLS.CertFile = v
	}
	if v := os.Getenv("VIBED_TLS_KEY_FILE"); v != "" {
		cfg.Auth.TLS.KeyFile = v
	}
	if v := os.Getenv("VIBED_TLS_AUTO"); v != "" {
		cfg.Auth.TLS.AutoTLS, _ = strconv.ParseBool(v)
	}

	// Limits overrides
	if v := os.Getenv("VIBED_LIMITS_MAX_TOTAL_FILE_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Limits.MaxTotalFileSize = n
		}
	}
	if v := os.Getenv("VIBED_LIMITS_MAX_FILE_COUNT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Limits.MaxFileCount = n
		}
	}
	if v := os.Getenv("VIBED_LIMITS_MAX_LOG_LINES"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Limits.MaxLogLines = n
		}
	}

	// GC overrides
	if v := os.Getenv("VIBED_GC_ENABLED"); v != "" {
		cfg.GC.Enabled, _ = strconv.ParseBool(v)
	}
	if v := os.Getenv("VIBED_GC_INTERVAL"); v != "" {
		cfg.GC.Interval = v
	}
	if v := os.Getenv("VIBED_GC_MAX_AGE"); v != "" {
		cfg.GC.MaxAge = v
	}
	if v := os.Getenv("VIBED_GC_DRY_RUN"); v != "" {
		cfg.GC.DryRun, _ = strconv.ParseBool(v)
	}

	// Tracing overrides (standard OTel env var takes precedence)
	if v := os.Getenv("VIBED_TRACING_ENABLED"); v != "" {
		cfg.Tracing.Enabled, _ = strconv.ParseBool(v)
	}
	if v := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); v != "" {
		cfg.Tracing.Endpoint = v
		cfg.Tracing.Enabled = true
	}
	if v := os.Getenv("VIBED_TRACING_ENDPOINT"); v != "" {
		cfg.Tracing.Endpoint = v
	}
	if v := os.Getenv("VIBED_TRACING_SAMPLE_RATE"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			cfg.Tracing.SampleRate = f
		}
	}

	// Rate limit overrides
	if v := os.Getenv("VIBED_RATE_LIMIT_ENABLED"); v != "" {
		cfg.Server.RateLimit.Enabled, _ = strconv.ParseBool(v)
	}
	if v := os.Getenv("VIBED_RATE_LIMIT_RPS"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			cfg.Server.RateLimit.RequestsPerSecond = f
		}
	}
	if v := os.Getenv("VIBED_RATE_LIMIT_BURST"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.Server.RateLimit.Burst = n
		}
	}
}

func validate(cfg *Config) error {
	validTransports := map[string]bool{"stdio": true, "http": true, "both": true}
	if !validTransports[cfg.Server.Transport] {
		return fmt.Errorf("server.transport must be one of: stdio, http, both (got %q)", cfg.Server.Transport)
	}

	validLogFormats := map[string]bool{"text": true, "json": true}
	if !validLogFormats[cfg.Server.LogFormat] {
		return fmt.Errorf("server.logFormat must be 'text' or 'json' (got %q)", cfg.Server.LogFormat)
	}
	validLogLevels := map[string]bool{"debug": true, "info": true, "warn": true, "error": true}
	if !validLogLevels[cfg.Server.LogLevel] {
		return fmt.Errorf("server.logLevel must be one of: debug, info, warn, error (got %q)", cfg.Server.LogLevel)
	}

	validTargets := map[string]bool{"auto": true, "kubernetes": true}
	if !validTargets[cfg.Deployment.PreferredTarget] {
		return fmt.Errorf("deployment.preferredTarget must be one of: auto, kubernetes (got %q)", cfg.Deployment.PreferredTarget)
	}

	// Built-in backends are always valid; an out-of-tree backend registered in
	// the store registry (via pkg/plugin) is accepted via the injected lister.
	// See extension.go.
	builtinStoreBackends := []string{"memory", "configmap", "sqlite"}
	if !contains(builtinStoreBackends, cfg.Store.Backend) && !listerHas(storeBackendLister, cfg.Store.Backend) {
		return fmt.Errorf("store.backend must be one of: %s (got %q)", availableNames(builtinStoreBackends, storeBackendLister), cfg.Store.Backend)
	}

	if cfg.Store.Backend == "sqlite" && cfg.Store.SQLite.Path == "" {
		return fmt.Errorf("store.sqlite.path is required when store.backend is sqlite")
	}

	if cfg.Registry.Enabled && cfg.Registry.URL == "" {
		return fmt.Errorf("registry.url is required when registry.enabled is true")
	}

	// Validate auth config
	if cfg.Auth.Enabled {
		// Built-in modes (including "" = the apikey default) are always valid; an
		// out-of-tree mode registered in the auth registry (via pkg/plugin) is
		// accepted via the injected lister. See extension.go.
		builtinAuthModes := []string{"apikey", "oauth", "oidc", "hived", ""}
		if !contains(builtinAuthModes, cfg.Auth.Mode) && !listerHas(authModeLister, cfg.Auth.Mode) {
			return fmt.Errorf("auth.mode must be one of: %s (got %q)", availableNames([]string{"apikey", "oauth", "oidc", "hived"}, authModeLister), cfg.Auth.Mode)
		}
		if cfg.Auth.Mode == "hived" && !cfg.Auth.Hived.Enabled() {
			return fmt.Errorf("auth.mode is 'hived' but auth.hived.hives is empty")
		}
		if err := validateHived(cfg.Auth.Hived); err != nil {
			return err
		}
		if (cfg.Auth.Mode == "apikey" || cfg.Auth.Mode == "oauth" || cfg.Auth.Mode == "") && len(cfg.Auth.APIKeys) == 0 {
			return fmt.Errorf("at least one API key (or proxy secret) is required when auth.mode is %q", cfg.Auth.Mode)
		}
		if cfg.Auth.Mode == "oidc" {
			if cfg.Auth.OIDC.Issuer == "" {
				return fmt.Errorf("auth.oidc.issuer is required when auth.mode is 'oidc'")
			}
			if cfg.Auth.OIDC.Audience == "" {
				return fmt.Errorf("auth.oidc.audience is required when auth.mode is 'oidc' (prevents cross-app token reuse)")
			}
		}
		validRoles := map[string]bool{"admin": true, "user": true, "": true}
		for _, key := range cfg.Auth.APIKeys {
			if !validRoles[key.Role] {
				return fmt.Errorf("auth.apiKeys[%q].role must be 'admin' or 'user' (got %q)", key.Name, key.Role)
			}
		}
	}

	if !cfg.Auth.Enabled && cfg.Auth.Hived.Enabled() {
		return fmt.Errorf("auth.hived needs auth.enabled")
	}
	if err := validateSPIFFE(cfg.Auth); err != nil {
		return err
	}
	if err := validatePDP(cfg.Authz.PDP); err != nil {
		return err
	}

	// Validate TLS config
	if cfg.Auth.TLS.Enabled {
		hasCerts := cfg.Auth.TLS.CertFile != "" && cfg.Auth.TLS.KeyFile != ""
		if !hasCerts && !cfg.Auth.TLS.AutoTLS {
			return fmt.Errorf("TLS enabled but no certificate configured: set certFile/keyFile or enable autoTLS")
		}
	}

	// Validate GC config
	if cfg.GC.Enabled {
		if _, err := time.ParseDuration(cfg.GC.Interval); err != nil {
			return fmt.Errorf("gc.interval must be a valid duration (got %q): %w", cfg.GC.Interval, err)
		}
		if _, err := time.ParseDuration(cfg.GC.MaxAge); err != nil {
			return fmt.Errorf("gc.maxAge must be a valid duration (got %q): %w", cfg.GC.MaxAge, err)
		}
	}

	return nil
}

// validateSPIFFE checks auth.spiffe. SPIFFE IDs are parsed again, strictly,
// when the server starts.
func validateSPIFFE(a AuthConfig) error {
	s := a.SPIFFE
	if !s.Enabled() {
		if s.MTLS.Addr != "" || s.JWT.Audience != "" {
			return fmt.Errorf("auth.spiffe needs a trustDomain")
		}
		return nil
	}
	if !a.Enabled {
		return fmt.Errorf("auth.spiffe needs auth.enabled")
	}
	if s.MTLS.Addr == "" && s.JWT.Audience == "" {
		return fmt.Errorf("auth.spiffe: set mtls.addr, jwt.audience or both")
	}
	prefix := "spiffe://" + s.TrustDomain + "/"
	if s.MTLS.Addr != "" {
		if len(s.MTLS.AllowedIDs) == 0 {
			return fmt.Errorf("auth.spiffe.mtls.allowedIDs is empty: no service could connect")
		}
		for _, id := range s.MTLS.AllowedIDs {
			if !strings.HasPrefix(id, prefix) {
				return fmt.Errorf("auth.spiffe.mtls.allowedIDs: %q is not in trust domain %q", id, s.TrustDomain)
			}
		}
	}
	if s.JWT.Audience != "" {
		if len(s.JWT.Allowed) == 0 {
			return fmt.Errorf("auth.spiffe.jwt.allowed is empty: no JWT-SVID would be accepted")
		}
		for _, p := range s.JWT.Allowed {
			if !strings.HasPrefix(p.ID, prefix) {
				return fmt.Errorf("auth.spiffe.jwt.allowed: %q is not in trust domain %q", p.ID, s.TrustDomain)
			}
			if p.Role != "" && p.Role != "user" && p.Role != "admin" {
				return fmt.Errorf("auth.spiffe.jwt.allowed[%q].role must be 'user' or 'admin'", p.ID)
			}
		}
	}
	return nil
}

// validateHived checks the shape of auth.hived. Keys are parsed when the
// verifier is built.
func validateHived(h HivedAuthConfig) error {
	seen := map[string]bool{}
	for i, hive := range h.Hives {
		if hive.Name == "" || len(hive.Name) > 63 || !hivedName.MatchString(hive.Name) {
			return fmt.Errorf("auth.hived.hives[%d].name %q: want 1 to 63 of [A-Za-z0-9._-], starting and ending with a letter or digit", i, hive.Name)
		}
		if seen[hive.Name] {
			return fmt.Errorf("auth.hived.hives: hive %q is listed twice", hive.Name)
		}
		seen[hive.Name] = true
		if len(hive.Keys) == 0 && hive.KeysURL == "" {
			return fmt.Errorf("auth.hived.hives[%q]: set keys, keysURL or both", hive.Name)
		}
		if hive.KeysRefresh < 0 {
			return fmt.Errorf("auth.hived.hives[%q].keysRefresh must not be negative", hive.Name)
		}
	}
	return nil
}

// hivedName is a valid label value, so a hive's name can label its jobs.
var hivedName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)

// AuthzConfig configures access decisions beyond the built-in owner/admin
// checks.
type AuthzConfig struct {
	// PDP asks a central policy decision point. Off while URL is empty.
	PDP PDPConfig `yaml:"pdp,omitempty"`
}

// PDPConfig is an OpenID AuthZEN Authorization API endpoint (ADR-0003,
// C.11). It only narrows: the built-in checks still apply, and the PDP can
// deny what they allow but never allow what they deny. No answer in time is
// a denial.
type PDPConfig struct {
	// URL is the PDP's base URL; vibeD posts to URL/access/v1/evaluation and
	// URL/access/v1/evaluations.
	URL string `yaml:"url,omitempty"`
	// Timeout bounds one request to the PDP. Default 1s.
	Timeout time.Duration `yaml:"timeout,omitempty"`
	// CacheTTL keeps a decision for this long, keyed by the whole request.
	// It bounds how long a revocation takes. 0 (default): no cache.
	CacheTTL time.Duration `yaml:"cacheTTL,omitempty"`
	// CacheSize bounds the cached decisions. Default 10000.
	CacheSize int `yaml:"cacheSize,omitempty"`
	// Token is the bearer token vibeD sends to the PDP: a value, or
	// "env:NAME" or "file:/path". Empty: none.
	Token string `yaml:"token,omitempty"`
}

// Enabled reports whether a PDP is configured.
func (p PDPConfig) Enabled() bool { return p.URL != "" }

func validatePDP(p PDPConfig) error {
	if !p.Enabled() {
		return nil
	}
	u, err := url.Parse(p.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("authz.pdp.url %q: want an http or https URL", p.URL)
	}
	if p.Timeout < 0 || p.CacheTTL < 0 || p.CacheSize < 0 {
		return fmt.Errorf("authz.pdp: timeout, cacheTTL and cacheSize must not be negative")
	}
	return nil
}
