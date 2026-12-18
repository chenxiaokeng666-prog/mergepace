//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// #654, Done when: an agent user can't open the worker's key files. The
// keys are saved as `mergepace login` saves them, in folders everyone may
// pass through, and agent-check runs as another user (nobody), as the
// worker runs it through sudo; it can't open them, and it can open a file
// left readable, so the check really looks. Needs root (to switch user)
// on Linux.
func TestAgentUserCantOpenTheKeys(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root to run as another user")
	}
	base, err := os.MkdirTemp("", "mp-agentuser-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	os.Chmod(base, 0o755)
	oldDir := keyDir
	t.Cleanup(func() { keyDir = oldDir })
	keyDir = func() (string, error) { return filepath.Join(base, "config", "mergepace"), nil }
	os.MkdirAll(filepath.Join(base, "config"), 0o755)
	for _, role := range []string{"builder", "reviewer"} {
		if _, err := saveKey(workerKey{Server: "https://mp.example", Token: "mpt_SECRET_" + role, Role: role}); err != nil {
			t.Fatal(err)
		}
	}
	public := filepath.Join(base, "public")
	os.WriteFile(public, []byte("x"), 0o644)
	// The test binary, where nobody may run it.
	self, _ := os.Executable()
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(base, "mergepace.test")
	if err := os.WriteFile(bin, b, 0o755); err != nil {
		t.Fatal(err)
	}
	check := func(paths ...string) (string, error) {
		cmd := exec.Command(bin, "-test.run=^TestAgentCheckHelper$")
		cmd.Env = []string{"MP_AGENT_CHECK=" + strings.Join(append([]string{"--worker-uid", "0", "--"}, paths...), "\n")}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	secrets := workerSecrets()
	if len(secrets) != 1+len(workerRoles) { // the folder and one key per role (#2499: the planner's too)
		t.Fatalf("secrets %v", secrets)
	}
	if out, err := check(secrets...); err != nil || !strings.Contains(out, "ok: user ID 65534") {
		t.Fatalf("the agent user could open the keys: %v\n%s", err, out)
	}
	if out, err := check(append(secrets, public)...); err == nil || !strings.Contains(out, "can open "+public) {
		t.Fatalf("a readable file wasn't found: %v\n%s", err, out)
	}
}

// TestAgentCheckHelper is agent-check inside the test binary, run as
// another user by TestAgentUserCantOpenTheKeys.
func TestAgentCheckHelper(t *testing.T) {
	args := os.Getenv("MP_AGENT_CHECK")
	if args == "" {
		t.Skip("run by TestAgentUserCantOpenTheKeys")
	}
	a := strings.Split(args, "\n")
	// worker-uid 0 stands for "not this user": the helper runs as nobody.
	if err := runAgentCheck(a, os.Stdout); err != nil {
		os.Stdout.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(0)
}

// #1119: agent-check --agent checks, as the agent user (nobody here), that
// the agent is installed and signed in, from that user's PATH, and says
// which in one line. A fake claude stands in; its auth status says
// loggedIn false while exiting 0, which still counts as not signed in.
func TestAgentCheckSignedInAsAgentUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root to run as another user")
	}
	base, err := os.MkdirTemp("", "mp-agentstate-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	os.Chmod(base, 0o755)
	self, _ := os.Executable()
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(base, "mergepace.test")
	if err := os.WriteFile(bin, b, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(base, "bin")
	os.Mkdir(fake, 0o755)
	writeClaude := func(loggedIn string) {
		script := "#!/bin/sh\nif [ \"$1\" = auth ]; then echo '{\"loggedIn\": " + loggedIn + "}'; fi\nexit 0\n"
		if err := os.WriteFile(filepath.Join(fake, "claude"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	check := func(path string) string {
		cmd := exec.Command(bin, "-test.run=^TestAgentCheckHelper$")
		cmd.Env = []string{"PATH=" + path, "MP_AGENT_CHECK=" + strings.Join([]string{"--worker-uid", "0", "--agent", "claude"}, "\n")}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 65534, Gid: 65534}}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("agent-check: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := check(filepath.Join(base, "nothing")); !strings.Contains(out, "state: not_installed") {
		t.Fatalf("no claude: %q", out)
	}
	writeClaude("false")
	if out := check(fake + ":/usr/bin:/bin"); !strings.Contains(out, "state: not_signed_in") {
		t.Fatalf("signed out: %q", out)
	}
	writeClaude("true")
	if out := check(fake + ":/usr/bin:/bin"); !strings.Contains(out, "state: ready") {
		t.Fatalf("signed in: %q", out)
	}
}
