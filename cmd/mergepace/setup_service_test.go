package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentpkg "github.com/mergepace/mergepace/internal/agent"
)

// The user unit runs this program's work with the PATH setup saw, quoted
// for systemd, and restarts it.
func TestSystemdUnit(t *testing.T) {
	got := systemdUnit(`/home/a b/.local/bin/mergepace`, `/usr/bin:/opt/n%de/bin:/x$y`)
	for _, want := range []string{
		`Environment="PATH=/usr/bin:/opt/n%%de/bin:/x$y"` + "\n",
		`ExecStart="/home/a b/.local/bin/mergepace" work` + "\n",
		"Restart=on-failure\n", "WantedBy=default.target\n", "After=network-online.target\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if got := systemdQuote("a\"b\\c$d\ne", true); got != `"a\"b\\c$$d e"` {
		t.Errorf("quote %s", got)
	}
	if strings.Contains(systemdUnit("/m", ""), "Environment=") {
		t.Error("an empty PATH is written")
	}
}

// The launchd agent runs this program's work at login, with the PATH and
// the log file, every value escaped for XML.
func TestLaunchdPlist(t *testing.T) {
	got := launchdPlist("/Users/a&b/mergepace", "/usr/bin:/opt/<n>", "/Users/a&b/Library/Logs/mergepace-worker.log")
	for _, want := range []string{
		"<string>/Users/a&amp;b/mergepace</string>\n\t\t<string>work</string>",
		"<key>PATH</key>\n\t\t<string>/usr/bin:/opt/&lt;n&gt;</string>",
		"<key>Label</key>\n\t<string>mergepace.worker</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>StandardErrorPath</key>\n\t<string>/Users/a&amp;b/Library/Logs/mergepace-worker.log</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

// fakeServiceSys is a machine whose commands are recorded; linger is what
// loginctl answers.
func fakeServiceSys(t *testing.T, goos, linger string, fail string) (serviceSys, *[]string, *bytes.Buffer) {
	var ran []string
	var out bytes.Buffer
	sys := serviceSys{goos: goos, home: t.TempDir(), user: "ann", uid: "501", path: "/usr/bin",
		exe: func() (string, error) { return "/opt/mergepace", nil }, out: &out, sleep: func(time.Duration) {},
		run: func(argv ...string) (string, error) {
			c := strings.Join(argv, " ")
			ran = append(ran, c)
			if fail != "" && strings.Contains(c, fail) {
				return "", errors.New(c + " failed")
			}
			if argv[0] == "loginctl" {
				return linger + "\n", nil
			}
			return "", nil
		}}
	return sys, &ran, &out
}

// Linux: the unit is written and started; with lingering off, it says how
// to start it with the machine instead of saying it does.
func TestInstallServiceLinux(t *testing.T) {
	for _, c := range []struct{ linger, want, not string }{
		{"Linger=yes", "It starts again when this machine starts.", "enable-linger"},
		{"Linger=no", "To start it with the machine, run (it may need an admin): loginctl enable-linger ann", "starts again when this machine starts"},
	} {
		sys, ran, out := fakeServiceSys(t, "linux", c.linger, "")
		if err := installService(sys); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(sys.home, ".config/systemd/user/mergepace-worker.service"))
		if err != nil || !strings.Contains(string(b), `ExecStart="/opt/mergepace" work`) {
			t.Fatalf("unit %q %v", b, err)
		}
		if got := strings.Join(*ran, "; "); got != "systemctl --user daemon-reload; systemctl --user enable mergepace-worker.service; systemctl --user restart mergepace-worker.service; loginctl show-user ann --property=Linger" {
			t.Fatalf("ran %s", got)
		}
		if !strings.Contains(out.String(), c.want) || strings.Contains(out.String(), c.not) {
			t.Fatalf("linger %s:\n%s", c.linger, out.String())
		}
	}
	sys, _, _ := fakeServiceSys(t, "linux", "", "enable")
	if err := installService(sys); err == nil || !strings.Contains(err.Error(), "didn't start") || !strings.Contains(err.Error(), "systemctl --user status") {
		t.Fatalf("err %v", err)
	}
}

// macOS: the agent is written, an older copy unloaded, the new one loaded.
func TestInstallServiceMac(t *testing.T) {
	sys, ran, out := fakeServiceSys(t, "darwin", "", "")
	if err := installService(sys); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sys.home, "Library/LaunchAgents/mergepace.worker.plist")
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), "<string>/opt/mergepace</string>") {
		t.Fatalf("plist %q %v", b, err)
	}
	if got := strings.Join(*ran, "; "); got != "launchctl bootout gui/501/mergepace.worker; launchctl bootstrap gui/501 "+path {
		t.Fatalf("ran %s", got)
	}
	if !strings.Contains(out.String(), "Installed the worker as a service") {
		t.Fatalf("out %s", out.String())
	}
	sys.goos = "windows"
	if err := installService(sys); err == nil || !strings.Contains(err.Error(), "Linux and macOS") {
		t.Fatalf("windows: %v", err)
	}
}

// #1119: bootstrap right after bootout can fail while the old job unloads:
// it is tried again, a second apart, and gives up after launchdTries.
func TestInstallServiceMacRetriesBootstrap(t *testing.T) {
	sys, ran, _ := fakeServiceSys(t, "darwin", "", "")
	fails := 2
	run := sys.run
	sys.run = func(argv ...string) (string, error) {
		if argv[1] == "bootstrap" && fails > 0 {
			fails--
			*ran = append(*ran, strings.Join(argv, " "))
			return "", errors.New("Bootstrap failed: 5: Input/output error")
		}
		return run(argv...)
	}
	var slept []time.Duration
	sys.sleep = func(d time.Duration) { slept = append(slept, d) }
	if err := installService(sys); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(*ran, "; "), "launchctl bootstrap"); n != 3 || len(slept) != 2 || slept[0] != launchdRetry {
		t.Fatalf("bootstrap tried %d times, slept %v", n, slept)
	}
	fails = 99
	*ran, slept = nil, nil
	if err := installService(sys); err == nil || !strings.Contains(err.Error(), "didn't start") || len(slept) != launchdTries-1 {
		t.Fatalf("always failing: %v, slept %v", err, slept)
	}
}

// At a terminal, setup gives one command at a time (install, then sign
// in) and waits for Enter until the agent is ready; without one, or when
// the input ends, it says the worker waits, and doesn't wait itself.
func TestSetupAgent(t *testing.T) {
	installed, signedIn := false, false
	fakeAgent(t, &installed, &signedIn)
	a, _ := agentpkg.For("claude")
	var out bytes.Buffer
	enter := 0
	in := readerFunc(func(p []byte) (int, error) {
		switch enter++; enter {
		case 1:
			installed = true
		case 2:
			signedIn = true
		}
		return copy(p, "\n"), nil
	})
	setupAgent(context.Background(), a, setupTerm{in: in, out: &out, interactive: true}, false)
	got := out.String()
	for _, want := range []string{
		"Claude Code isn't installed on this machine. Run npm install -g @anthropic-ai/claude-code in another terminal, then press Enter.\n",
		"Claude Code isn't signed in on this machine. Run claude in another terminal, then press Enter.\n",
		"Claude Code is installed and signed in.\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	signedIn = false
	out.Reset()
	// Without a terminal, the worker started here says it itself (once);
	// a service's worker writes to its log, so setup says it.
	setupAgent(context.Background(), a, setupTerm{in: strings.NewReader("never read"), out: &out}, false)
	if got := out.String(); got != "" {
		t.Errorf("no terminal, worker next: %q", got)
	}
	setupAgent(context.Background(), a, setupTerm{in: strings.NewReader("never read"), out: &out}, true)
	if got := out.String(); got != "Claude Code isn't signed in on this machine: run claude on this machine. Until then the worker waits and Mergepace offers it nothing; it checks again every minute.\n" {
		t.Errorf("no terminal, service next: %q", got)
	}
	// The input ends: the worker at a terminal stops and says what to run;
	// a service waits.
	out.Reset()
	setupAgent(context.Background(), a, setupTerm{in: strings.NewReader(""), out: &out, interactive: true}, false)
	if !strings.HasSuffix(out.String(), "No answer.\n") || strings.Contains(out.String(), "waits") {
		t.Errorf("input ended, worker next: %q", out.String())
	}
	out.Reset()
	setupAgent(context.Background(), a, setupTerm{in: strings.NewReader(""), out: &out, interactive: true}, true)
	if !strings.HasSuffix(out.String(), "No answer: the service waits, offered nothing, until you run claude here; it checks again every minute.\n") {
		t.Errorf("input ended, service next: %q", out.String())
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// setup --service on a machine with no key says to run the screen's line
// first; with keys it installs the service in place of running the worker.
func TestSetupServiceFlag(t *testing.T) {
	withKeyDir(t)
	old := startService
	t.Cleanup(func() { startService = old })
	services := 0
	startService = func() error { services++; return nil }
	if err := runSetup([]string{"--service"}); err == nil || !strings.Contains(err.Error(), "--service at its end") || services != 0 {
		t.Fatalf("no keys: %v", err)
	}
	// An expired key, or one for another server, isn't a working one.
	saveKey(workerKey{Server: "https://mp.example.com", Token: "t", Role: "builder", Repos: []string{"a/b"}, Expires: time.Now().Add(-time.Hour)})
	if err := runSetup([]string{"--service"}); err == nil || services != 0 {
		t.Fatalf("expired key: %v", err)
	}
	saveKey(workerKey{Server: "https://mp.example.com", Token: "t", Role: "builder", Repos: []string{"a/b"}, Expires: time.Now().Add(time.Hour)})
	if err := runSetup([]string{"--service", "--server", "https://other.example.com"}); err == nil || services != 0 {
		t.Fatalf("key for another server: %v", err)
	}
	if err := runSetup([]string{"--service", "--server", "https://mp.example.com"}); err != nil || services != 1 {
		t.Fatalf("keys: %v, services %d", err, services)
	}
	if err := runSetup([]string{"--service"}); err != nil || services != 2 {
		t.Fatalf("keys, no server named: %v, services %d", err, services)
	}
	if err := runSetup([]string{"--service", "--agent-user", "mp"}); err == nil || !strings.Contains(err.Error(), "two steps") {
		t.Fatalf("with --agent-user: %v", err)
	}
	// On a system with no service manager Mergepace knows, --service fails
	// before the code is used.
	oldOS := setupGOOS
	t.Cleanup(func() { setupGOOS = oldOS })
	setupGOOS = "windows"
	if err := runSetup([]string{"--service", "--server", "http://127.0.0.1:1", "--code", "BCDF-GHJK"}); err == nil || !strings.Contains(err.Error(), "Linux and macOS") || services != 2 {
		t.Fatalf("windows: %v", err)
	}
}

// #1119: when setup can't read which agent users this account has, it
// says so instead of skipping the sign-in check silently, and the worker
// still starts (it stops there itself, with the fix).
func TestReadyThenStartSaysWhyNoCheck(t *testing.T) {
	withKeyDir(t)
	me, err := user.Current()
	if err != nil {
		t.Skip("no current user")
	}
	writeAgentUsers(t, agentUsers{Worker: me.Username, Builder: "mpa-builder", Reviewer: "mpa-reviewer", Runner: agentRunner}, 0o666)
	var out bytes.Buffer
	started := 0
	if err := readyThenStart(context.Background(), setupTerm{in: strings.NewReader(""), out: &out}, func() error { started++; return nil }, false); err != nil || started != 1 {
		t.Fatalf("err %v, started %d", err, started)
	}
	if !strings.HasPrefix(out.String(), "Couldn't check the agent's sign-in here: ") {
		t.Fatalf("out %q", out.String())
	}
}
