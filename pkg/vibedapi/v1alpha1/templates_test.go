package v1alpha1

import "testing"

func TestCanonicalTemplate(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"static-nginx", "static"}, // deprecated alias
		{"static", "static"},
		{"node-24", "node-24"},
		{"my-custom-slot", "my-custom-slot"},
		{"", ""},
		{"Static-Nginx", "Static-Nginx"}, // names are case-sensitive, like the pool names
	} {
		if got := CanonicalTemplate(tc.in); got != tc.want {
			t.Errorf("CanonicalTemplate(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
