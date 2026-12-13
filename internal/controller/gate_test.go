package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/vibed-project/vibeD/internal/templatevalidate"
)

func TestConfigMapTemplateGate(t *testing.T) {
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	c := fake.NewClientBuilder().WithScheme(s).Build()

	// Seed the validation ConfigMap the gate reads: node-24 invalid, python-313 valid.
	v := &templatevalidate.Validator{Client: c, Namespace: "vibed-apps"}
	if err := v.Persist(context.Background(), []templatevalidate.Result{
		{Template: "node-24", Valid: false, Reason: "wrong language"},
		{Template: "python-313", Valid: true},
		{Template: "go-123", Pending: true, Reason: "no Ready warm-pool pod for this slot yet"},
	}); err != nil {
		t.Fatalf("persist: %v", err)
	}

	g := &ConfigMapTemplateGate{Client: c, Namespace: "vibed-apps"}

	if d, reason := g.Check(context.Background(), "node-24"); d != GateDeny || reason == "" {
		t.Errorf("invalid slot: decision=%v reason=%q, want deny with a reason", d, reason)
	}
	if d, _ := g.Check(context.Background(), "python-313"); d != GateAllow {
		t.Errorf("valid slot: decision=%v, want allow", d)
	}
	if d, _ := g.Check(context.Background(), "never-validated"); d != GateAllow {
		t.Errorf("unvalidated slot: decision=%v, want allow (warm-up window)", d)
	}
	if d, _ := g.Check(context.Background(), "go-123"); d != GateAllow {
		t.Errorf("pending slot (no Ready pool pod yet): decision=%v, want allow (#189)", d)
	}
}

func TestConfigMapTemplateGateStrict(t *testing.T) {
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("scheme: %v", err)
	}
	const validatedID = "docker-pullable://repo/image@sha256:aaaaaaaaaaaa"
	const driftedID = "docker-pullable://repo/image@sha256:bbbbbbbbbbbb"

	// Warm pod for python-313 still runs the validated image; a separate pod
	// for ts-22 has drifted (tag was re-pushed since validation).
	readyPod := func(slot, imageID string) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      slot + "-pool-0",
				Namespace: "vibed-apps",
				Labels:    map[string]string{"vibed.dev/template": slot},
			},
			Status: corev1.PodStatus{
				Phase: corev1.PodRunning,
				PodIP: "10.0.0.1",
				Conditions: []corev1.PodCondition{
					{Type: corev1.PodReady, Status: corev1.ConditionTrue},
				},
				ContainerStatuses: []corev1.ContainerStatus{{ImageID: imageID}},
			},
		}
	}
	c := fake.NewClientBuilder().WithScheme(s).
		WithObjects(readyPod("python-313", validatedID), readyPod("ts-22", driftedID)).
		Build()
	v := &templatevalidate.Validator{Client: c, Namespace: "vibed-apps"}
	if err := v.Persist(context.Background(), []templatevalidate.Result{
		{Template: "node-24", Valid: false, Reason: "wrong language"},
		{Template: "python-313", Valid: true, ImageID: validatedID},
		{Template: "ts-22", Valid: true, ImageID: validatedID}, // pod now serves driftedID
		{Template: "missing-id", Valid: true, ImageID: ""},     // ancient result, no digest captured
		{Template: "go-123", Pending: true, Reason: "no Ready warm-pool pod"},
	}); err != nil {
		t.Fatalf("persist: %v", err)
	}

	g := &ConfigMapTemplateGate{Client: c, Namespace: "vibed-apps", Strict: true}

	cases := []struct {
		slot      string
		want      GateDecision
		reasonSub string
	}{
		{"node-24", GateDeny, "wrong language"},            // recorded failure: always denied
		{"python-313", GateAllow, ""},                      // valid + ImageID matches live pod
		{"never-validated", GateWait, "not yet validated"}, // strict: warm-up waits, never fails
		{"go-123", GateWait, "no Ready warm-pool pod"},     // strict: pending waits (#189)
		{"ts-22", GateWait, "image has changed"},           // strict: digest drift awaits re-validation
		{"missing-id", GateWait, "no recorded ImageID"},    // strict: legacy result awaits re-validation
	}
	for _, tc := range cases {
		t.Run(tc.slot, func(t *testing.T) {
			d, reason := g.Check(context.Background(), tc.slot)
			if d != tc.want {
				t.Fatalf("decision=%v, want %v (reason=%q)", d, tc.want, reason)
			}
			if tc.reasonSub != "" && !strings.Contains(reason, tc.reasonSub) {
				t.Errorf("reason %q does not contain %q", reason, tc.reasonSub)
			}
		})
	}
}
