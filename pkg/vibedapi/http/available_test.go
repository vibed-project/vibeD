package vibedhttp

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

func TestAPIAppAvailable(t *testing.T) {
	app := &vibedv1.VibedApp{}
	app.Status.Phase = vibedv1.PhaseReady
	ready := metav1.Condition{Type: vibedv1.ConditionReady, Status: metav1.ConditionTrue, Reason: "Running", Message: "user process listening"}

	app.Status.Conditions = []metav1.Condition{ready}
	if got := toAPIApp(app); got.Available != nil || *got.Reason != "Running" {
		t.Errorf("unknown health: available=%v reason=%q, want no available field", got.Available, *got.Reason)
	}

	app.Status.Conditions = []metav1.Condition{ready, {Type: vibedv1.ConditionAvailable, Status: metav1.ConditionTrue, Reason: "Healthy"}}
	if got := toAPIApp(app); got.Available == nil || !*got.Available || *got.Reason != "Running" {
		t.Errorf("available: got %+v, want available=true and the Ready reason", got)
	}

	app.Status.Conditions[1] = metav1.Condition{Type: vibedv1.ConditionAvailable, Status: metav1.ConditionFalse, Reason: "LoaderUnreachable", Message: "no answer"}
	if got := toAPIApp(app); got.Available == nil || *got.Available || *got.Reason != "LoaderUnreachable" || *got.Message != "no answer" {
		t.Errorf("unavailable: got %+v, want available=false with its cause", got)
	}
	if got := toAPIApp(app); got.Phase != "Ready" {
		t.Errorf("phase = %s, want Ready", got.Phase)
	}
}
