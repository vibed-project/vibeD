package v1alpha1

import (
	"testing"

	"github.com/vibed-project/vibeD/pkg/api"
)

func TestStatusFromPhase(t *testing.T) {
	cases := map[Phase]api.ArtifactStatus{
		PhasePending:   api.StatusPending,
		PhaseClaiming:  api.StatusPending,
		PhaseStarting:  api.StatusDeploying,
		PhaseReady:     api.StatusRunning,
		PhaseSuspended: api.StatusSuspended,
		PhaseFailed:    api.StatusFailed,
		"":             api.StatusPending,
		"Unknown":      api.StatusPending,
	}
	for phase, want := range cases {
		if got := StatusFromPhase(phase); got != want {
			t.Errorf("StatusFromPhase(%q) = %q, want %q", phase, got, want)
		}
	}
}
