package runneragent

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
)

// The control-API bearer token must never be readable by the user process,
// which is untrusted code running as the SAME uid in the same container. Three
// places would expose it:
//
//   - the user process's own environment (closed by buildEnv's VIBED_ filter);
//   - the environment of any ancestor process, readable as /proc/<pid>/environ
//     by any same-uid process — including PID 1 (tini), which is started with
//     the container env, so an env-delivered token leaks no matter what the
//     agent does with its own copy;
//   - the agent's memory (/proc/<agent>/environ, /proc/<agent>/mem).
//
// The token is therefore delivered as a FILE in a pod-private emptyDir (staged
// there by an init container from the Secret, which is never mounted into the
// runtime container), read once at startup and deleted before the control API
// serves anything — so it is gone before any user code can run. The agent then
// marks itself non-dumpable (see hardenProcess), which makes its /proc entries
// root-owned and unreadable to the same-uid workload.

// LoadTokenFile reads the bearer token from path and removes the file. A
// missing file yields ("", nil): the Secret is optional, and RequireAuth decides
// whether an absent token is fatal. Failing to delete the file is an error —
// leaving it in place would hand the token to the user process.
func LoadTokenFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading agent token file %s: %w", path, err)
	}
	if err := os.Remove(path); err != nil {
		return "", fmt.Errorf("removing agent token file %s after reading it (it must not stay readable by the user process; mount it from a writable emptyDir, not directly from the Secret): %w", path, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// StageTokenFile copies the token from src (the read-only Secret mount) to dst
// (the pod-private emptyDir the runtime container sees) with mode 0600. A
// missing src is not an error: the Secret is optional and the agent then starts
// without a token. It is the body of `vibed-agent stage-token`, run as an init
// container so the Secret itself is never mounted where user code runs.
func StageTokenFile(src, dst string) error {
	in, err := os.Open(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("opening token source %s: %w", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("creating staged token %s: %w", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("writing staged token %s: %w", dst, err)
	}
	return out.Close()
}
