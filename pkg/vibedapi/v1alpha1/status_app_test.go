package v1alpha1

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/vibed-project/vibeD/pkg/api"
)

func TestStatusFromApp(t *testing.T) {
	avail := func(s metav1.ConditionStatus) []metav1.Condition {
		return []metav1.Condition{{Type: ConditionAvailable, Status: s}}
	}
	for name, tc := range map[string]struct {
		phase Phase
		conds []metav1.Condition
		want  api.ArtifactStatus
	}{
		"ready, health unknown": {PhaseReady, nil, api.StatusRunning},
		"ready, available":      {PhaseReady, avail(metav1.ConditionTrue), api.StatusRunning},
		"ready, unavailable":    {PhaseReady, avail(metav1.ConditionFalse), api.StatusUnavailable},
		// The phase wins everywhere else, even if a stale condition is left.
		"suspended": {PhaseSuspended, avail(metav1.ConditionFalse), api.StatusSuspended},
		"starting":  {PhaseStarting, avail(metav1.ConditionFalse), api.StatusDeploying},
	} {
		app := &VibedApp{Status: VibedAppStatus{Phase: tc.phase, Conditions: tc.conds}}
		if got := StatusFromApp(app); got != tc.want {
			t.Errorf("%s: StatusFromApp = %q, want %q", name, got, tc.want)
		}
	}
}
