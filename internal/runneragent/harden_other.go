//go:build !linux

package runneragent

// HardenProcess is a no-op off Linux: the agent only runs in Linux sandboxes,
// and the /proc exposure it closes is Linux-specific. Present so the package
// builds (and its tests run) on developer machines.
func HardenProcess() error { return nil }
