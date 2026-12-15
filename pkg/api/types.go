package api

import (
	"fmt"
	"time"
)

// DeploymentTarget represents a supported deployment backend.
type DeploymentTarget string

const (
	TargetAuto       DeploymentTarget = "auto"
	TargetKubernetes DeploymentTarget = "kubernetes"
	TargetSandbox    DeploymentTarget = "sandbox"
)

// ArtifactStatus represents the lifecycle state of a deployed artifact.
type ArtifactStatus string

const (
	StatusPending   ArtifactStatus = "pending"
	StatusBuilding  ArtifactStatus = "building"
	StatusDeploying ArtifactStatus = "deploying"
	StatusRunning   ArtifactStatus = "running"
	StatusFailed    ArtifactStatus = "failed"
	StatusDeleted   ArtifactStatus = "deleted"
	// StatusSuspended means the app's compute was released (spec.suspended):
	// it does not serve at its URL until it is resumed or redeployed.
	StatusSuspended ArtifactStatus = "suspended"
	// StatusUnavailable means the app is deployed but not serving right now,
	// for example because its runtime is down. It recovers without a redeploy
	// once the cause is gone.
	StatusUnavailable ArtifactStatus = "unavailable"
)

// DeployMode is retained as a persisted artifact attribute. With the legacy
// Instant-Preview path removed in v0.3.1 every artifact is ModeBuilt; the type
// stays so the store schema (and any historical "preview" rows) round-trip
// cleanly, and so a future mode distinction can slot in without a migration.
type DeployMode string

const (
	// ModeBuilt is a durable artifact backed by a built or static image.
	ModeBuilt DeployMode = "built"
)

// Artifact is the central domain object representing a deployed workload.
type Artifact struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	OwnerID     string            `json:"owner_id,omitempty"`
	Namespace   string            `json:"namespace,omitempty"`
	Status      ArtifactStatus    `json:"status"`
	Target      DeploymentTarget  `json:"target"`
	ImageRef    string            `json:"image_ref,omitempty"`
	URL         string            `json:"url,omitempty"`
	Port        int               `json:"port,omitempty"`
	EnvVars     map[string]string `json:"-"`
	SecretRefs  map[string]string `json:"-"` // env var name → "secret-name:key"
	Language    string            `json:"language,omitempty"`
	Mode        DeployMode        `json:"mode,omitempty"`         // "preview" (fast-path runner) or "built"
	StaticFiles string            `json:"static_files,omitempty"` // ConfigMap name for static content (skip build)
	Error       string            `json:"error,omitempty"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	StorageRef  string            `json:"storage_ref,omitempty"`
	Version     int               `json:"version"`               // Current version number (1-based, 0 = pre-versioning)
	VersionID   string            `json:"version_id,omitempty"`  // Unique ID for this version snapshot
	SharedWith  []string          `json:"shared_with,omitempty"` // UserIDs with read-only access
}

// ArtifactSummary is a lightweight view of an artifact for list responses.
type ArtifactSummary struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	OwnerID    string           `json:"owner_id,omitempty"`
	Namespace  string           `json:"namespace,omitempty"`
	Status     ArtifactStatus   `json:"status"`
	Target     DeploymentTarget `json:"target"`
	Mode       DeployMode       `json:"mode,omitempty"`
	URL        string           `json:"url,omitempty"`
	CreatedAt  time.Time        `json:"created_at"`
	UpdatedAt  time.Time        `json:"updated_at"`
	Version    int              `json:"version"`
	SharedWith []string         `json:"shared_with,omitempty"`
}

// ArtifactVersion represents a point-in-time snapshot of an artifact.
type ArtifactVersion struct {
	VersionID  string            `json:"version_id"`
	ArtifactID string            `json:"artifact_id"`
	Version    int               `json:"version"`
	ImageRef   string            `json:"image_ref"`
	StorageRef string            `json:"storage_ref,omitempty"`
	EnvVars    map[string]string `json:"-"`
	SecretRefs map[string]string `json:"-"`
	Status     ArtifactStatus    `json:"status"`
	URL        string            `json:"url,omitempty"`
	CreatedAt  time.Time         `json:"created_at"`
	CreatedBy  string            `json:"created_by"`
}

// User represents a vibeD user identity.
type User struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Email        string    `json:"email,omitempty"`
	Role         string    `json:"role"`
	Status       string    `json:"status"`
	Provider     string    `json:"provider"`                // "local" (API key) or "oidc"
	DepartmentID string    `json:"department_id,omitempty"` // FK to departments table
	APIKeyHash   string    `json:"-"`                       // SHA256 hash of runtime API key; never in JSON
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// UserWithKey is returned only when creating a user with an API key.
// The APIKey field is the plaintext key shown once at creation time.
type UserWithKey struct {
	User
	APIKey string `json:"api_key,omitempty"`
}

// Department represents an organizational unit for grouping users.
type Department struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Namespace string    `json:"namespace"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AuditEvent is one recorded mutating action (deploy, delete, rollback) for
// the governance audit trail. Append-only; queried via the admin audit API.
//
// The first block is always populated. The remaining fields are optional
// enrichment (empty unless a caller supplies them): the core fills TenantID and
// SourceHash on deploys; SessionID, PolicyDecision, and Before/After are left for
// an out-of-tree recorder/store (e.g. tamper-evident audit + SIEM export) to use.
type AuditEvent struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Actor   string    `json:"actor"`            // authenticated user ID ("" if unauthenticated)
	Action  string    `json:"action"`           // deploy | delete | rollback
	Target  string    `json:"target"`           // app/artifact name
	Outcome string    `json:"outcome"`          // ok | denied | error
	Detail  string    `json:"detail,omitempty"` // error message or context, when relevant

	TenantID       string `json:"tenant_id,omitempty"`       // tenant the action belonged to
	SessionID      string `json:"session_id,omitempty"`      // auth session identifier
	SourceHash     string `json:"source_hash,omitempty"`     // sha256 of the deployed source
	PolicyDecision string `json:"policy_decision,omitempty"` // deploy-time policy verdict
	Before         string `json:"before,omitempty"`          // prior state (governance diff)
	After          string `json:"after,omitempty"`           // new state (governance diff)
}

// ShareLink represents a public shareable link to an artifact.
type ShareLink struct {
	Token       string     `json:"token"`
	ArtifactID  string     `json:"artifact_id"`
	CreatedBy   string     `json:"created_by"`
	HasPassword bool       `json:"has_password"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	Revoked     bool       `json:"revoked"`
	URL         string     `json:"url,omitempty"`
}

// ErrShareLinkNotFound is returned when a share link token does not exist.
type ErrShareLinkNotFound struct {
	Token string
}

func (e *ErrShareLinkNotFound) Error() string {
	return fmt.Sprintf("share link %q not found", e.Token)
}

// ErrPasswordRequired is returned when a share link requires a password.
type ErrPasswordRequired struct{}

func (e *ErrPasswordRequired) Error() string {
	return "password required"
}

// ErrVersionNotFound is returned when a specific version does not exist.
type ErrVersionNotFound struct {
	ArtifactID string
	Version    int
}

func (e *ErrVersionNotFound) Error() string {
	return fmt.Sprintf("version %d of artifact %q not found", e.Version, e.ArtifactID)
}

// TargetInfo describes the availability of a deployment target.
type TargetInfo struct {
	Name        DeploymentTarget `json:"name"`
	Available   bool             `json:"available"`
	Preferred   bool             `json:"preferred"`
	Description string           `json:"description"`
}

// ToSummary converts an Artifact to an ArtifactSummary.
func (a *Artifact) ToSummary() ArtifactSummary {
	return ArtifactSummary{
		ID:         a.ID,
		Name:       a.Name,
		OwnerID:    a.OwnerID,
		Status:     a.Status,
		Target:     a.Target,
		Mode:       a.Mode,
		URL:        a.URL,
		CreatedAt:  a.CreatedAt,
		UpdatedAt:  a.UpdatedAt,
		Version:    a.Version,
		SharedWith: a.SharedWith,
	}
}
