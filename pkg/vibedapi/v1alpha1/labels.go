package v1alpha1

import "strings"

// Label keys vibeD stamps on VibedApp objects for owner/department filtering
// (quota counting, list scoping). The authoritative owner is always
// spec.owner; these labels mirror it (sanitized) only so they're selectable.
const (
	LabelOwner      = "vibed.dev/owner"
	LabelDepartment = "vibed.dev/department"
	// LabelTenant identifies the tenant an app belongs to. It is stamped only in
	// multi-tenant mode (a non-empty tenant ID); the single-tenant default omits
	// it, so existing single-tenant apps are unchanged.
	LabelTenant = "vibed.dev/tenant"
)

// SanitizeLabel makes an arbitrary identity safe as a Kubernetes label value:
// at most 63 chars of [A-Za-z0-9-_.], starting and ending with an alphanumeric
// (or empty). Invalid runes become '_', the result is cut to 63 chars, and any
// leading/trailing '-', '_' or '.' left over is trimmed, so the API server
// never rejects an object for its labels. Quota counting relies on the deploy
// path and the enforcer producing the SAME sanitized value, so both call this.
//
// For any input whose earlier sanitized form ("_"-replace + 63-char cut) was
// already a valid label value, the output is unchanged: the trim only touches
// values the API server would have rejected, so labels already stored on
// existing objects keep matching.
func SanitizeLabel(s string) string {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			out = append(out, byte(r))
		default:
			out = append(out, '_')
		}
	}
	if len(out) > 63 {
		out = out[:63]
	}
	return strings.Trim(string(out), "-_.")
}
