//go:build e2ecluster

package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	vibedv1 "github.com/vibed-project/vibeD/pkg/vibedapi/v1alpha1"
)

// attackerPy runs inside sandbox A. GET /probe?target=<ip:port> collects every
// credential-shaped thing A can read (its env, files under /run,
// /var/run/secrets and /etc/vibed-agent, and any readable /proc/*/environ) and
// replays each, plus no auth at all, against the agent at target's /inject.
// It reports the status codes it got; "blocked" means the connection itself
// failed (e.g. the agent-control NetworkPolicy dropped it).
const attackerPy = `import json, os, urllib.request, urllib.error
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import urlparse, parse_qs

def candidates():
    seen = []
    def add(v):
        v = v.strip()
        if 8 <= len(v) <= 4096 and v not in seen:
            seen.append(v)
    for v in os.environ.values():
        add(v)
    for root in ("/run", "/var/run/secrets", "/etc/vibed-agent"):
        for d, _, files in os.walk(root):
            for f in files:
                try:
                    data = open(os.path.join(d, f), errors="ignore").read(65536)
                except Exception:
                    continue
                add(data)
                for line in data.splitlines():
                    add(line)
    for pid in os.listdir("/proc"):
        if pid.isdigit():
            try:
                for kv in open("/proc/%s/environ" % pid, "rb").read().split(b"\0"):
                    if b"=" in kv:
                        add(kv.split(b"=", 1)[1].decode(errors="ignore"))
            except Exception:
                pass
    return seen[:300]

def attack(target):
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    body = json.dumps({"command": ["true"], "source_url": "http://127.0.0.1:1/x.tar.gz"}).encode()
    results = {}
    cands = candidates()
    attempts = [None] + cands
    for i, tok in enumerate(attempts):
        req = urllib.request.Request("http://%s/inject" % target, data=body, method="POST",
                                     headers={"Content-Type": "application/json"})
        if tok is not None:
            req.add_header("Authorization", "Bearer " + tok.replace("\n", " ")[:4000])
        try:
            code = str(opener.open(req, timeout=3).status)
        except urllib.error.HTTPError as e:
            code = str(e.code)
        except Exception:
            # The connection itself failed (a NetworkPolicy drops it): every
            # other attempt would too, so count them all and stop waiting.
            results["blocked"] = results.get("blocked", 0) + len(attempts) - i
            break
        results[code] = results.get(code, 0) + 1
    return {"candidates": len(cands), "results": results,
            "token_file_present": os.path.exists("/run/vibed-agent/token")}

class H(BaseHTTPRequestHandler):
    def do_GET(self):
        u = urlparse(self.path)
        if u.path != "/probe":
            body = b"attacker-ready"
        else:
            body = json.dumps(attack(parse_qs(u.query)["target"][0])).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(body)

HTTPServer(("", int(os.environ.get("PORT", "8080"))), H).serve_forever()
`

const victimPy = `import os
from http.server import BaseHTTPRequestHandler, HTTPServer

class H(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b"victim-ok")

HTTPServer(("", int(os.environ.get("PORT", "8080"))), H).serve_forever()
`

type attackReport struct {
	Candidates       int            `json:"candidates"`
	Results          map[string]int `json:"results"`
	TokenFilePresent bool           `json:"token_file_present"`
}

// TestClusterCrossSandboxAgentAuth is the cluster regression test for
// GHSA-68h4-xcp6-5j3v: code running in one sandbox must not be able to drive
// another sandbox's agent with anything it can read. Every attempt must be
// refused (401) or never connect (NetworkPolicy); a 2xx, or any other 4xx/5xx
// (meaning the request got past auth), fails the test.
func TestClusterCrossSandboxAgentAuth(t *testing.T) {
	base := requireServer(t)
	c := k8sClient(t)
	waitTemplateValid(t, c, "python-313", 3*time.Minute)

	const attacker, victim = "e2e-attacker", "e2e-victim"
	// requirements.txt is what routes a tarball to the python template.
	deployApp(t, base, victim, map[string]string{"app.py": victimPy, "requirements.txt": ""})
	t.Cleanup(func() { deleteApp(base, victim) })
	deployApp(t, base, attacker, map[string]string{"app.py": attackerPy, "requirements.txt": ""})
	t.Cleanup(func() { deleteApp(base, attacker) })

	v := waitPhase(t, c, victim, 3*time.Minute, vibedv1.PhaseReady, vibedv1.PhaseFailed)
	a := waitPhase(t, c, attacker, 3*time.Minute, vibedv1.PhaseReady, vibedv1.PhaseFailed)
	if v.Status.Phase != vibedv1.PhaseReady || a.Status.Phase != vibedv1.PhaseReady {
		t.Fatalf("apps not Ready (victim=%q attacker=%q): the controller itself could not inject; %+v", v.Status.Phase, a.Status.Phase, a.Status.Conditions)
	}
	if v.Status.PodIP == "" {
		t.Fatal("victim has no pod IP")
	}

	// Two targets: the victim's agent (cross-sandbox, may also be dropped by
	// the agent-control NetworkPolicy), and the attacker's OWN agent over
	// loopback, which no NetworkPolicy can block, so the token check itself
	// is always exercised.
	cross := runAttack(t, a.Status.URL, v.Status.PodIP+":9000")
	t.Logf("cross-sandbox: %d candidates (+ no auth) against %s: %v", cross.Candidates, v.Status.PodIP, cross.Results)
	own := runAttack(t, a.Status.URL, "127.0.0.1:9000")
	t.Logf("own agent over loopback: %v", own.Results)

	if cross.Candidates == 0 {
		t.Fatal("attacker found nothing to try; the probe is broken")
	}
	if cross.TokenFilePresent {
		t.Error("a staged agent token file is readable in the attacker's sandbox")
	}
	for code, n := range cross.Results {
		if code != "401" && code != "blocked" {
			t.Errorf("cross-sandbox: %d attempt(s) got %s: something the attacker could read got past auth", n, code)
		}
	}
	for code, n := range own.Results {
		if code != "401" {
			t.Errorf("own agent: %d attempt(s) got %s, want 401 (the token check must reject everything the workload can read)", n, code)
		}
	}
}

func runAttack(t *testing.T, appURL, target string) attackReport {
	t.Helper()
	probe := appURL + "/probe?target=" + url.QueryEscape(target)
	var rep attackReport
	deadline := time.Now().Add(2 * time.Minute)
	for {
		resp, err := (&http.Client{Timeout: 60 * time.Second}).Get(probe)
		if err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && json.Unmarshal(raw, &rep) == nil && rep.Results != nil {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("attacker app at %s never answered the probe (last err %v)", appURL, err)
		}
		time.Sleep(3 * time.Second)
	}
	return rep
}
