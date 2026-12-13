package controller

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vibed-project/vibeD/internal/templatevalidate"
)

// GateDecision is a TemplateGate verdict for one claim attempt.
type GateDecision int

const (
	// GateAllow lets the claim proceed.
	GateAllow GateDecision = iota
	// GateWait holds the app in Claiming and retries: the slot's validity is
	// not known yet (no Ready pool pod, not validated, or awaiting
	// re-validation after an image change). Never terminal.
	GateWait
	// GateDeny is a recorded validation failure: the app goes Failed with
	// TemplateInvalid until the image or slot config is fixed.
	GateDeny
)

func (d GateDecision) String() string {
	switch d {
	case GateAllow:
		return "allow"
	case GateWait:
		return "wait"
	default:
		return "deny"
	}
}

// TemplateGate decides whether an app may claim a sandbox of a given template,
// based on bring-your-own base-image validation. Only a *recorded failure*
// denies (terminal). Everything that is merely not known yet (the warm-up
// window after install, a pool with no Ready pod, a result awaiting
// re-validation) is allowed in the default mode and makes the claim wait in
// strict mode, so a deploy is never failed by a validation race.
//
// With Strict=true the gate is fail-closed and additionally compares the live
// warm-pool pod's resolved ImageID against the validated ImageID, so a
// mutable-tag content swap holds new claims until the slot is re-validated.
type TemplateGate interface {
	Check(ctx context.Context, template string) (decision GateDecision, reason string)
}

// AllowAllTemplateGate is the default (no validation wired) — used in tests and
// when validation is disabled.
type AllowAllTemplateGate struct{}

func (AllowAllTemplateGate) Check(context.Context, string) (GateDecision, string) {
	return GateAllow, ""
}

// ConfigMapTemplateGate reads the validator's results from the
// vibed-template-validation ConfigMap.
type ConfigMapTemplateGate struct {
	Client    client.Client
	Namespace string
	// Strict flips the warmup-window default from fail-open to fail-closed:
	// a slot with no usable result waits, and a Valid result is only honored
	// when the live warm-pool pod's resolved ImageID still matches the
	// validated ImageID. Use this for production clusters where deploys must
	// not race ahead of validation.
	Strict bool
}

func (g *ConfigMapTemplateGate) Check(ctx context.Context, template string) (GateDecision, string) {
	// unknown is the verdict for "validity not known yet": fail-open by
	// default, wait (never deny) in strict mode.
	unknown := func(reason string) (GateDecision, string) {
		if g.Strict {
			return GateWait, reason + " (strict mode)"
		}
		return GateAllow, ""
	}
	res, found, err := templatevalidate.LoadResult(ctx, g.Client, g.Namespace, template)
	if err != nil {
		return unknown(fmt.Sprintf("template validation ConfigMap unreadable: %v", err))
	}
	if !found {
		return unknown("template not yet validated; it is checked when a warm-pool pod becomes Ready")
	}
	if res.Pending {
		return unknown(res.Reason)
	}
	if !res.Valid {
		return GateDeny, res.Reason
	}
	if g.Strict {
		// Belt-and-braces: even when the recorded result is Valid, a mutable
		// tag may have been re-pushed since validation. Results without an
		// ImageID (legacy records, or the warm pod hadn't pulled yet) and a
		// live pod whose ImageID differs both wait for re-validation, which
		// the new pod becoming Ready triggers.
		if res.ImageID == "" {
			return GateWait, "validation result has no recorded ImageID — awaiting re-validation (strict mode)"
		}
		liveID, ok := templatevalidate.CurrentImageID(ctx, g.Client, g.Namespace, template)
		if !ok {
			return GateWait, "no Ready warm-pool pod to check image identity against (strict mode)"
		}
		if liveID != res.ImageID {
			return GateWait, fmt.Sprintf("warm-pool pod image has changed since validation (was %s, now %s) — awaiting re-validation", shortID(res.ImageID), shortID(liveID))
		}
	}
	return GateAllow, ""
}

// shortID trims a kubelet-style ImageID to its last 12 digest chars for
// human-readable diagnostics in deny reasons.
func shortID(id string) string {
	if i := len(id); i > 12 {
		return "…" + id[i-12:]
	}
	return id
}
