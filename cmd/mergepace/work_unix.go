//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

// stopTree makes cmd run in its own process group and, when its context
// ends (--max-minutes, or the worker being stopped), kills that whole
// group: the agent and every program it started, not just the agent.
func stopTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group's ID is the agent's process ID (Setpgid).
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
