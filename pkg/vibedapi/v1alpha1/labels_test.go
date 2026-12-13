package v1alpha1

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/util/validation"
)

func TestSanitizeLabel(t *testing.T) {
	long := strings.Repeat("a", 70)
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"already valid", "alice", "alice"},
		{"valid with separators", "a.b-c_d", "a.b-c_d"},
		{"email", "alice@example.com", "alice_example.com"},
		{"trailing at", "user@", "user"},
		{"leading at", "@user", "user"},
		{"pipe subject", "a|b", "a_b"},
		{"provider subject", "auth0|12345", "auth0_12345"},
		{"leading and trailing separators", "-._abc._-", "abc"},
		{"only invalid runes", "@@@", ""},
		{"only separators", "-_.", ""},
		{"unicode", "jürgen", "j_rgen"},
		{"long", long, strings.Repeat("a", 63)},
		{"cut lands on separator", strings.Repeat("a", 62) + "@bbb", strings.Repeat("a", 62)},
		{"cut lands on several separators", strings.Repeat("a", 60) + "---bbb", strings.Repeat("a", 60)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeLabel(tc.in)
			if got != tc.want {
				t.Errorf("SanitizeLabel(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if errs := validation.IsValidLabelValue(got); len(errs) > 0 {
				t.Errorf("SanitizeLabel(%q) = %q is not a valid label value: %v", tc.in, got, errs)
			}
		})
	}
}

// legacySanitizeLabel is SanitizeLabel as it was before it trimmed leading
// and trailing separators. Kept here only to prove the upgrade is safe.
func legacySanitizeLabel(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			out = append(out, r)
		default:
			out = append(out, '_')
		}
	}
	if len(out) > 63 {
		out = out[:63]
	}
	return string(out)
}

// TestSanitizeLabelKeepsStoredValues: wherever the old function produced a
// value the API server accepted (so it may be stored on an existing VibedApp),
// the new one must produce the same value, or quota counts and owner-scoped
// lists would stop matching existing apps after an upgrade.
func TestSanitizeLabelKeepsStoredValues(t *testing.T) {
	inputs := []string{
		"", "alice", "alice@example.com", "auth0|12345", "a.b-c_d", "jürgen",
		"user@", "@user", "-x-", "x", strings.Repeat("a", 70),
		strings.Repeat("a", 62) + "@bbb", "apikey-ci", "Alice.Smith",
	}
	for _, in := range inputs {
		old := legacySanitizeLabel(in)
		if len(validation.IsValidLabelValue(old)) > 0 {
			continue // the API server never stored this value
		}
		if got := SanitizeLabel(in); got != old {
			t.Errorf("SanitizeLabel(%q) = %q, but the previously stored value is %q", in, got, old)
		}
	}
}
