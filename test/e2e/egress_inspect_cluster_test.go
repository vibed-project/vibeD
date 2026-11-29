//go:build e2ecluster

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// issuerPy: GET /issuer?host=h opens an HTTPS tunnel to h:443 through the
// sandbox's HTTPS_PROXY, verifying with the default trust store (which the
// chart points at the egress CA bundle), and reports who issued the
// certificate it was shown. The app never sees the gateway's decisions, only
// the certificate, exactly like a real client.
const issuerPy = `import http.client, json, os, ssl
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlparse, parse_qs

def issuer(host):
    p = urlparse(os.environ["HTTPS_PROXY"])
    c = http.client.HTTPSConnection(p.hostname, p.port, context=ssl.create_default_context(), timeout=15)
    c.set_tunnel(host, 443)
    try:
        c.request("GET", "/", headers={"Host": host})
        status = c.getresponse().status
        iss = dict(x[0] for x in c.sock.getpeercert()["issuer"])
        return {"status": status, "org": iss.get("organizationName", ""), "cn": iss.get("commonName", "")}
    except Exception as e:
        return {"error": "%s: %s" % (type(e).__name__, e)}
    finally:
        c.close()

class H(BaseHTTPRequestHandler):
    def do_GET(self):
        u = urlparse(self.path)
        if u.path == "/issuer":
            body = issuer(parse_qs(u.query)["host"][0])
            body["ssl_cert_file"] = os.environ.get("SSL_CERT_FILE", "")
            body = json.dumps(body).encode()
        else:
            body = b"issuer-ready"
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body)

HTTPServer(("", int(os.environ.get("PORT", "8080"))), H).serve_forever()
`

type issuerReport struct {
	Status      int    `json:"status"`
	Org         string `json:"org"`
	CN          string `json:"cn"`
	Error       string `json:"error"`
	SSLCertFile string `json:"ssl_cert_file"`
}

// TestClusterEgressInspect checks that egress TLS inspection is per app and
// per host: only the app that declared a credential for example.com gets its
// HTTPS to example.com terminated by the gateway (certificate from the vibeD
// egress CA, which the sandbox trusts); its other hosts, and every other
// app's traffic to the same host, stay blind tunnels showing the real
// certificate. Needs the Envoy engine with egressControl.credentials.enabled
// and outbound internet from the cluster; opt in with VIBED_E2E_INSPECT=1.
func TestClusterEgressInspect(t *testing.T) {
	if os.Getenv("VIBED_E2E_INSPECT") != "1" {
		t.Skip("set VIBED_E2E_INSPECT=1 (envoy engine + egressControl.credentials.enabled)")
	}
	base := requireServer(t)
	c := k8sClient(t)
	waitTemplateValid(t, c, "python-313", 3*time.Minute)

	const declares, other = "e2e-inspect-yes", "e2e-inspect-no"
	hosts := []string{"example.com", "example.org"}
	files := map[string]string{"app.py": issuerPy, "requirements.txt": ""}
	deployAppEgress(t, base, declares, files, hosts)
	t.Cleanup(func() { deleteApp(base, declares) })
	deployAppEgress(t, base, other, files, hosts)
	t.Cleanup(func() { deleteApp(base, other) })

	yes := waitPhase(t, c, declares, 4*time.Minute, vibedv1.PhaseReady, vibedv1.PhaseFailed)
	no := waitPhase(t, c, other, 4*time.Minute, vibedv1.PhaseReady, vibedv1.PhaseFailed)
	if yes.Status.Phase != vibedv1.PhaseReady || no.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("apps not Ready (yes=%q no=%q): %+v", yes.Status.Phase, no.Status.Phase, yes.Status.Conditions)
	}

	// Before any credential is declared, nobody is inspected.
	if r := probeIssuer(t, yes.Status.URL, "example.com", func(r issuerReport) bool { return r.Org != "" }); r.Org == "vibeD" {
		t.Fatalf("inspected before any credential was declared: %+v", r)
	}

	// Declare a credential for example.com on one app only. (The deploy API
	// gains this field in a later change; patch the VibedApp directly.)
	ctx := context.Background()
	var app vibedv1.VibedApp
	if err := c.Get(ctx, client.ObjectKey{Namespace: yes.Namespace, Name: yes.Name}, &app); err != nil {
		t.Fatal(err)
	}
	patch := client.MergeFrom(app.DeepCopy())
	app.Spec.Egress.Credentials = []vibedv1.EgressCredential{{
		Name: "probe", Host: "example.com", Header: "X-Probe-Token", ValueFrom: "file:/etc/vibed/egress-secrets/probe",
	}}
	if err := c.Patch(ctx, &app, patch); err != nil {
		t.Fatalf("patch credentials: %v", err)
	}

	// The gateway picks the change up from its VibedApp watch.
	got := probeIssuer(t, yes.Status.URL, "example.com", func(r issuerReport) bool { return r.Org == "vibeD" })
	// 200 also proves the declared (valid) credential was supplied: an
	// unusable one makes the gateway refuse with 403 credential_unavailable.
	if got.Org != "vibeD" || got.Status != http.StatusOK {
		t.Fatalf("declaring app's HTTPS to example.com was not inspected (or didn't verify): %+v", got)
	}
	t.Logf("declaring app, example.com: issuer %q/%q, upstream status %d (SSL_CERT_FILE=%s)", got.Org, got.CN, got.Status, got.SSLCertFile)

	for _, tc := range []struct{ name, url, host string }{
		{"declaring app, undeclared host", yes.Status.URL, "example.org"},
		{"other app, same host", no.Status.URL, "example.com"},
	} {
		r := probeIssuer(t, tc.url, tc.host, func(r issuerReport) bool { return r.Org != "" })
		if r.Org == "vibeD" || r.Org == "" {
			t.Errorf("%s: want the real certificate through a blind tunnel, got %+v", tc.name, r)
		} else {
			t.Logf("%s: issuer %q (blind tunnel)", tc.name, r.Org)
		}
	}
}

// probeIssuer polls the app until done(report) or the deadline, returning
// the last report.
func probeIssuer(t *testing.T, appURL, host string, done func(issuerReport) bool) issuerReport {
	t.Helper()
	probe := appURL + "/issuer?host=" + url.QueryEscape(host)
	var last issuerReport
	deadline := time.Now().Add(2 * time.Minute)
	for {
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Get(probe)
		if err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var r issuerReport
			if resp.StatusCode == http.StatusOK && json.Unmarshal(raw, &r) == nil {
				last = r
				if done(r) {
					return r
				}
			}
		}
		if time.Now().After(deadline) {
			t.Logf("probe %s: last report %+v (err %v)", probe, last, err)
			return last
		}
		time.Sleep(3 * time.Second)
	}
}
