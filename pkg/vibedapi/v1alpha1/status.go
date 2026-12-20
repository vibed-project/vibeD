package v1alpha1

import (
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/vibed-project/vibeD/pkg/api"
)

// StatusFromApp is the display status of an app: StatusFromPhase, except that
// a Ready app whose health checks fail is unavailable rather than running.
func StatusFromApp(app *VibedApp) api.ArtifactStatus {
	if UnavailableCondition(app) != nil {
		return api.StatusUnavailable
	}
	return StatusFromPhase(app.Status.Phase)
}

// UnavailableCondition returns the Available condition of a Ready app that is
// not serving, which explains why, and nil for every other app.
func UnavailableCondition(app *VibedApp) *metav1.Condition {
	if app.Status.Phase != PhaseReady {
		return nil
	}
	if c := meta.FindStatusCondition(app.Status.Conditions, ConditionAvailable); c != nil && c.Status == metav1.ConditionFalse {
		return c
	}
	return nil
}

// StatusFromPhase maps a VibedApp lifecycle phase onto the artifact-status
// display vocabulary the /v1 API, MCP tools, and SSE event bridge all speak.
// It doesn't know about health: use StatusFromApp for an app's status.
// It lives here — beside the Phase constants — so those producers share one
// source of truth and their phase→status translations cannot drift apart.
func StatusFromPhase(p Phase) api.ArtifactStatus {
	switch p {
	case PhasePending, PhaseClaiming:
		return api.StatusPending
	case PhaseStarting:
		return api.StatusDeploying
	case PhaseReady:
		return api.StatusRunning
	case PhaseSuspended:
		// Compute is released and the route torn down, so a suspended app
		// must never read as running (its URL does not serve until resumed).
		return api.StatusSuspended
	case PhaseFailed:
		return api.StatusFailed
	default:
		return api.StatusPending
	}
}
