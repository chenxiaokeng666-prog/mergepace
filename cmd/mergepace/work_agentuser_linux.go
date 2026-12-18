//go:build linux

package main

import "syscall"

// dieWithParent makes the runner get SIGTERM when sudo, its parent, ends
// (the worker killed it after the grace time), so it stops the agent's
// tree instead of leaving it running.
func dieWithParent() {
	_, _, _ = syscall.RawSyscall(syscall.SYS_PRCTL, syscall.PR_SET_PDEATHSIG, uintptr(syscall.SIGTERM), 0)
}
