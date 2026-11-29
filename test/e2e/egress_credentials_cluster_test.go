//go:build e2ecluster

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// e2eSecret is the value the workflow stores in the Secret the gateway
// mounts (key "probe"). It must reach the upstream and nowhere else.
const e2eSecret = "e2e-egress-secret-7f3a9c"

// echoPy: GET /echo?host=h fetches https://h/headers through HTTPS_PROXY and
// returns the upstream's view of the request headers, plus what the app
// itself can see: its PROBE_KEY env and whether the secret appears anywhere
// in its environment or readable files.
const echoPy = `import json, os, urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlparse, parse_qs

# Passed reversed, so the sandbox env never holds the secret itself.
SECRET = os.environ.get("VIBED_E2E_LOOK_FOR_REVERSED", "")[::-1]

def visible():
    hits = [k for k, v in os.environ.items() if SECRET and SECRET in v]
    for root in ("/workspace", "/tmp", "/etc", "/run"):
        for d, _, files in os.walk(root):
            for f in files:
                try:
                    if SECRET and SECRET in open(os.path.join(d, f), errors="ignore").read(1 << 20):
                        hits.append(os.path.join(d, f))
                except Exception:
                    pass
    return hits

def echo(host):
    req = urllib.request.Request("https://%s/headers" % host, headers={"X-Probe-Token": "app-sent-this", "User-Agent": "vibed-e2e"})
    try:
        body = json.loads(urllib.request.urlopen(req, timeout=20).read())
        return {k.lower(): v for k, v in body.get("headers", {}).items()}
    except Exception as e:
        return {"error": "%s: %s" % (type(e).__name__, e)}

class H(BaseHTTPRequestHandler):
    def do_GET(self):
        u = urlparse(self.path)
        if u.path == "/echo":
            out = {"upstream": echo(parse_qs(u.query)["host"][0]),
                   "probe_key": os.environ.get("PROBE_KEY", ""), "visible": visible()}
            body = json.dumps(out).encode()
        else:
            body = b"echo-ready"
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body)

HTTPServer(("", int(os.environ.get("PORT", "8080"))), H).serve_forever()
`

type echoReport struct {
	Upstream map[string]any `json:"upstream"`
	ProbeKey string         `json:"probe_key"`
	Visible  []string       `json:"visible"`
}

// TestClusterEgressCredentialInjection deploys through the public API with a
// credential and checks the whole contract: the upstream receives the real
// secret in the declared header (overwriting what the app sent), the app
// only ever sees a placeholder, and an app without the credential reaching
// the same host gets nothing added. The deploy API refuses a reference
// outside allowedRefs. Needs VIBED_E2E_INSPECT=1 and outbound internet to an
// HTTPS header echo (default httpbin.org; VIBED_E2E_ECHO_HOST overrides).
func TestClusterEgressCredentialInjection(t *testing.T) {
	if os.Getenv("VIBED_E2E_INSPECT") != "1" {
		t.Skip("set VIBED_E2E_INSPECT=1 (envoy engine + egress credentials)")
	}
	echoHost := os.Getenv("VIBED_E2E_ECHO_HOST")
	if echoHost == "" {
		echoHost = "httpbin.org"
	}
	base := requireServer(t)
	c := k8sClient(t)
	waitTemplateValid(t, c, "python-313", 3*time.Minute)

	files := map[string]string{"app.py": echoPy, "requirements.txt": ""}
	egress := func(creds string) string {
		return `{"allowed_hosts":["` + echoHost + `"]` + creds + `}`
	}
	cred := func(ref string) string {
		return `,"credentials":[{"name":"probe","host":"` + echoHost + `","header":"X-Probe-Token","format":"Token {{value}}","value_from":"` + ref + `","placeholder_env":"PROBE_KEY"}]`
	}
	env := `[{"name":"VIBED_E2E_LOOK_FOR_REVERSED","value":"` + reverse(e2eSecret) + `"}]`

	// The API refuses a reference outside allowedRefs before anything runs.
	if code, body := deployMeta(t, base, "e2e-cred-denied", files,
		`{"name":"e2e-cred-denied","egress":`+egress(cred("file:/var/run/secrets/kubernetes.io/serviceaccount/token"))+`}`); code != http.StatusBadRequest || !strings.Contains(body, "allowedRefs") {
		t.Fatalf("disallowed reference: got %d %s, want 400 mentioning allowedRefs", code, body)
	}

	const with, without = "e2e-cred-yes", "e2e-cred-no"
	if code, body := deployMeta(t, base, with, files, `{"name":"`+with+`","env":`+env+`,"egress":`+egress(cred("file:/etc/vibed/egress-secrets/probe"))+`}`); code >= 300 {
		t.Fatalf("deploy with credential: %d %s", code, body)
	}
	t.Cleanup(func() { deleteApp(base, with) })
	if code, body := deployMeta(t, base, without, files, `{"name":"`+without+`","env":`+env+`,"egress":`+egress("")+`}`); code >= 300 {
		t.Fatalf("deploy without credential: %d %s", code, body)
	}
	t.Cleanup(func() { deleteApp(base, without) })

	yes := waitPhase(t, c, with, 4*time.Minute, vibedv1.PhaseReady, vibedv1.PhaseFailed)
	no := waitPhase(t, c, without, 4*time.Minute, vibedv1.PhaseReady, vibedv1.PhaseFailed)
	if yes.Status.Phase != vibedv1.PhaseReady || no.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("apps not Ready (yes=%q no=%q): %+v", yes.Status.Phase, no.Status.Phase, yes.Status.Conditions)
	}

	r := probeEcho(t, yes.Status.URL, echoHost)
	if got := r.Upstream["x-probe-token"]; got != "Token "+e2eSecret {
		t.Fatalf("upstream got X-Probe-Token=%v, want the injected secret (report %+v)", got, r)
	}
	if r.ProbeKey == "" || strings.Contains(r.ProbeKey, e2eSecret) {
		t.Fatalf("PROBE_KEY must be a placeholder, got %q", r.ProbeKey)
	}
	if len(r.Visible) != 0 {
		t.Fatalf("the secret is visible inside the sandbox at %v", r.Visible)
	}
	t.Logf("declaring app: upstream saw the injected header; app sees PROBE_KEY=%q and no secret", r.ProbeKey)

	r = probeEcho(t, no.Status.URL, echoHost)
	if got := r.Upstream["x-probe-token"]; got != "app-sent-this" {
		t.Fatalf("app without the credential: upstream got X-Probe-Token=%v, want the app's own value untouched", got)
	}
}

func deployMeta(t *testing.T, base, name string, files map[string]string, meta string) (int, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	src, _ := mw.CreateFormFile("source", "source.tar.gz")
	if _, err := src.Write(buildTarball(t, files)); err != nil {
		t.Fatal(err)
	}
	f, _ := mw.CreateFormField("metadata")
	_, _ = f.Write([]byte(meta))
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/deploy", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("POST /v1/deploy %s: %v", name, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func probeEcho(t *testing.T, appURL, host string) echoReport {
	t.Helper()
	var last echoReport
	deadline := time.Now().Add(2 * time.Minute)
	for {
		resp, err := (&http.Client{Timeout: 45 * time.Second}).Get(appURL + "/echo?host=" + host)
		if err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var r echoReport
			if resp.StatusCode == http.StatusOK && json.Unmarshal(raw, &r) == nil {
				last = r
				if _, failed := r.Upstream["error"]; !failed && len(r.Upstream) > 0 {
					return r
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("echo through %s never succeeded; last report %+v (err %v)", appURL, last, err)
		}
		time.Sleep(3 * time.Second)
	}
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}
