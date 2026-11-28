//go:build linux

package runneragent

import "syscall"

const prSetDumpable = 4 // PR_SET_DUMPABLE, <linux/prctl.h>

// HardenProcess marks the agent non-dumpable. The kernel then makes the
// agent's /proc/<pid>/{environ,mem,maps,...} root-owned and refuses
// ptrace-mode access to them from any caller without CAP_SYS_PTRACE — which
// the same-uid, capability-less user process does not have. Without this, user
// code can read the control-API token straight out of its parent with
// `cat /proc/$PPID/environ` (or its heap via /proc/$PPID/mem when Yama
// ptrace_scope is 0).
//
// Dumpability is reset to the default on execve, so the user process the agent
// starts is unaffected (its own /proc stays readable for debugging tools).
func HardenProcess() error {
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetDumpable, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
