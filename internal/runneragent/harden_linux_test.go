//go:build linux

package runneragent

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

const hardenHelperEnv = "VIBED_TEST_HARDEN_HELPER"

// TestHardenProcess_ChildCannotReadParentEnviron reproduces GHSA-68h4's bypass:
// a same-uid child reading its parent's /proc/<ppid>/environ. A helper process
// (this test binary re-executed) holds a secret in its env, optionally hardens
// itself, then spawns a child that tries to read the helper's environ.
func TestHardenProcess_ChildCannotReadParentEnviron(t *testing.T) {
	if os.Getenv(hardenHelperEnv) != "" {
		return // running as the helper's TestMain path; see init below
	}
	if os.Geteuid() == 0 {
		t.Skip("root holds CAP_SYS_PTRACE and can read any environ; run as non-root")
	}
	run := func(harden bool) (string, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.Env = append(os.Environ(), hardenHelperEnv+"="+strconv.FormatBool(harden), "VIBED_SECRET_PROBE=leaked-value")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// Control: without hardening the child CAN read it, proving the probe works.
	out, err := run(false)
	if err != nil {
		t.Fatalf("control helper failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "leaked-value") {
		t.Fatalf("control: child could not read an unhardened parent's environ; probe is broken:\n%s", out)
	}

	out, err = run(true)
	if err != nil {
		t.Fatalf("hardened helper failed: %v\n%s", err, out)
	}
	if strings.Contains(out, "leaked-value") {
		t.Fatalf("child read the hardened parent's environ:\n%s", out)
	}
}

func init() {
	v := os.Getenv(hardenHelperEnv)
	if v == "" {
		return
	}
	if v == "true" {
		if err := HardenProcess(); err != nil {
			os.Stdout.WriteString("harden failed: " + err.Error())
			os.Exit(1)
		}
	}
	// The child gets a clean env (no secret) and reads its parent's.
	b, _ := exec.Command("/bin/sh", "-c", `cat /proc/$PPID/environ 2>&1 | tr '\0' '\n'; true`).CombinedOutput()
	os.Stdout.Write(b)
	os.Exit(0)
}
