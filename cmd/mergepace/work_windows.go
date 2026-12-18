//go:build windows

package main

import (
	"os/exec"
	"strconv"
)

// stopTree makes cmd's cancel, when its context ends (--max-minutes, or
// the worker being stopped), stop the agent's whole process tree: the
// agent and every program it started, not just the agent.
func stopTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		pid := strconv.Itoa(cmd.Process.Pid)
		if err := exec.Command("taskkill", "/T", "/F", "/PID", pid).Run(); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}
