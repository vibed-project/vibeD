// Command vibed-runner-agent is the in-pod agent that runs inside a pooled
// runner container. It exposes vibeD's control API for injecting user source
// and supervising the user process. See internal/runneragent.
//
// It is configured entirely from the environment so the runner image needs no
// arguments:
//
//	VIBED_AGENT_CONTROL_ADDR  control API listen address   (default ":9000")
//	VIBED_AGENT_WORKDIR       where user source is written  (default "/workspace")
//	VIBED_AGENT_TOKEN_FILE    file holding the control-API bearer token; read
//	                          once and DELETED at startup (preferred; see below)
//	VIBED_AGENT_TOKEN         legacy: the token itself (default: none). Avoid —
//	                          an env-delivered token is readable by the user
//	                          process via /proc/1/environ of the init (tini).
//	VIBED_AGENT_AUTH          "legacy" (default): shared bearer token, above.
//	                          "jwt": per-sandbox tokens minted by the controller
//	                          for this pod and one action (internal/sandboxauth).
//	                          The shared token is then never accepted.
//	VIBED_POD_UID             jwt mode: this pod's UID (downward API), the only
//	                          audience the agent accepts. Required in jwt mode.
//	VIBED_AGENT_PUBKEYS       jwt mode: the controller's public keys as PEM, for
//	                          sandboxes that can't mount files (backend plugins);
//	                          wins over VIBED_AGENT_PUBKEYS_DIR when set
//	VIBED_AGENT_PUBKEYS_DIR   jwt mode: mounted ConfigMap with the controller's
//	                          public keys (default "/etc/vibed-agent/pubkeys").
//	VIBED_AGENT_APP_PORT      default port for the user app  (default 8080)
//	VIBED_AGENT_LOG_LINES     user-process log ring size     (default 500)
//	VIBED_TEMPLATE_LANGUAGE   image's declared language, reported by GET /info
//	VIBED_RUNTIME_PROBE       cmd /info runs to prove the runtime (e.g. "node --version")
//
// The container image should run this under a minimal init (e.g. tini) so
// orphaned grandchildren of the user process are reaped.
//
// `vibed-agent stage-token <src> <dst>` is a helper for the init container: it
// copies the token from the (read-only) Secret mount into the pod-private
// emptyDir that VIBED_AGENT_TOKEN_FILE points at, so the Secret itself is never
// mounted into the container that runs user code.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/vibed-project/vibeD/internal/runneragent"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))

	if len(os.Args) > 1 && os.Args[1] == "stage-token" {
		if len(os.Args) != 4 {
			logger.Error("usage: vibed-agent stage-token <src> <dst>")
			os.Exit(2)
		}
		if err := runneragent.StageTokenFile(os.Args[2], os.Args[3]); err != nil {
			logger.Error("staging agent token failed", "error", err)
			os.Exit(1)
		}
		return
	}

	// Before anything sensitive is in memory: make our /proc entries unreadable
	// to the same-uid user process (GHSA-68h4-xcp6-5j3v).
	if err := runneragent.HardenProcess(); err != nil {
		logger.Error("marking agent non-dumpable failed; refusing to start", "error", err)
		os.Exit(1)
	}

	mode := env("VIBED_AGENT_AUTH", "legacy")
	if mode != "legacy" && mode != "jwt" {
		logger.Error("unknown VIBED_AGENT_AUTH; refusing to start", "value", mode, "want", "legacy|jwt")
		os.Exit(1)
	}

	token := os.Getenv("VIBED_AGENT_TOKEN")
	if path := os.Getenv("VIBED_AGENT_TOKEN_FILE"); path != "" {
		t, err := runneragent.LoadTokenFile(path)
		if err != nil {
			logger.Error("loading agent token failed; refusing to start", "error", err)
			os.Exit(1)
		}
		if t != "" {
			token = t
		}
	}
	var verifier runneragent.TokenVerifier
	if mode == "jwt" {
		// The token file (if any) was still read and deleted above, so a
		// misconfigured pod never leaves a shared token lying around; but its
		// value is discarded: jwt mode never accepts the shared token.
		if token != "" {
			logger.Warn("a shared agent token was configured but VIBED_AGENT_AUTH=jwt ignores it; remove it from the pod spec")
			token = ""
		}
		var (
			j   *runneragent.JWTAuth
			err error
		)
		if pemKeys := os.Getenv("VIBED_AGENT_PUBKEYS"); pemKeys != "" {
			// Sandboxes without mountable files (runtime backend plugins,
			// e.g. Substrate actors) carry the public keys in env.
			j, err = runneragent.NewJWTAuthPEM(os.Getenv("VIBED_POD_UID"), []byte(pemKeys), logger)
		} else {
			j, err = runneragent.NewJWTAuth(os.Getenv("VIBED_POD_UID"), env("VIBED_AGENT_PUBKEYS_DIR", "/etc/vibed-agent/pubkeys"), logger)
		}
		if err != nil {
			logger.Error("jwt agent auth misconfigured; refusing to start", "error", err)
			os.Exit(1)
		}
		verifier = j
		logger.Info("control API uses per-sandbox tokens", "mode", mode)
	} else if os.Getenv("VIBED_AGENT_TOKEN") != "" {
		logger.Warn("VIBED_AGENT_TOKEN is set in the environment: the user process can read it from its init's /proc/1/environ. Deliver it via VIBED_AGENT_TOKEN_FILE instead (the Helm chart does).")
	}

	cfg := runneragent.Config{
		ControlAddr:  env("VIBED_AGENT_CONTROL_ADDR", ":9000"),
		Workdir:      env("VIBED_AGENT_WORKDIR", "/workspace"),
		Token:        token,
		RequireAuth:  os.Getenv("VIBED_AGENT_REQUIRE_AUTH") == "true",
		Verifier:     verifier,
		AppPort:      envInt("VIBED_AGENT_APP_PORT", 8080),
		LogLines:     envInt("VIBED_AGENT_LOG_LINES", 500),
		Logger:       logger,
		Language:     os.Getenv("VIBED_TEMPLATE_LANGUAGE"),
		RuntimeProbe: os.Getenv("VIBED_RUNTIME_PROBE"),
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	if err := runneragent.New(cfg).Run(ctx); err != nil {
		logger.Error("runner agent exited with error", "error", err)
		os.Exit(1)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}
