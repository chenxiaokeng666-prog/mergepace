package main

// mergepace setup --service (#1071): installs the worker as a user service
// so it starts with the machine, a systemd user unit on Linux and a launchd
// agent on macOS. The files are written by the pure functions below
// (systemdUnit, launchdPlist); the commands that load them go through
// serviceSys, replaced in tests. Design: docs/design/launch/README.md, "The
// agents you need, set up in one step" › "2. One command (setup code)" ›
// "Starts the worker".

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The service's names: the systemd unit and the launchd label.
const (
	serviceUnit  = "mergepace-worker.service"
	serviceLabel = "mergepace.worker"
)

// serviceSys is what installing the service touches (replaced in tests).
type serviceSys struct {
	goos string
	home string // the user's home folder
	user string // the user's login name
	uid  string
	path string // PATH for the worker, so it finds the agent as here
	exe  func() (string, error)
	// run runs a command and returns its output.
	run func(argv ...string) (string, error)
	// sleep waits between tries (time.Sleep).
	sleep func(time.Duration)
	out   io.Writer
}

// launchd's bootstrap is tried launchdTries times, launchdRetry apart.
const (
	launchdTries = 5
	launchdRetry = time.Second
)

func realServiceSys() (serviceSys, error) {
	u, err := user.Current()
	if err != nil {
		return serviceSys{}, fmt.Errorf("finding your account: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return serviceSys{}, fmt.Errorf("finding your home folder: %w", err)
	}
	return serviceSys{goos: runtime.GOOS, home: home, user: u.Username, uid: u.Uid, path: os.Getenv("PATH"), exe: os.Executable, out: os.Stdout, sleep: time.Sleep,
		run: func(argv ...string) (string, error) {
			out, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
			if err != nil {
				return string(out), fmt.Errorf("%s failed: %v: %s", shellJoin(argv), err, strings.TrimSpace(string(out)))
			}
			return string(out), nil
		}}, nil
}

// installService writes the service for this program's `mergepace work`
// (which reads the settings file setup wrote) and starts it now.
func installService(sys serviceSys) error {
	exe, err := sys.exe()
	if err != nil {
		return fmt.Errorf("finding this program: %w", err)
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	if err := serviceSupported(sys.goos); err != nil {
		return err
	}
	if sys.goos == "darwin" {
		return installLaunchd(sys, exe)
	}
	return installSystemd(sys, exe)
}

// serviceSupported says whether --service can install a service on goos:
// Linux (systemd) and macOS (launchd).
func serviceSupported(goos string) error {
	if goos == "linux" || goos == "darwin" {
		return nil
	}
	return errors.New("--service works on Linux and macOS: on this computer, leave --service out and keep mergepace work running another way (docs/worker.md)")
}

// installSystemd writes and starts the user unit, then checks lingering:
// without it, a user unit starts when the user logs in, not at boot.
func installSystemd(sys serviceSys, exe string) error {
	dir := filepath.Join(sys.home, ".config", "systemd", "user")
	path := filepath.Join(dir, serviceUnit)
	if err := writeServiceFile(path, systemdUnit(exe, sys.path)); err != nil {
		return err
	}
	// restart, not enable --now: --now leaves a running unit alone, so
	// running setup again (after an upgrade) would keep the old worker.
	// restart also starts a stopped unit.
	for _, argv := range [][]string{
		{"systemctl", "--user", "daemon-reload"},
		{"systemctl", "--user", "enable", serviceUnit},
		{"systemctl", "--user", "restart", serviceUnit},
	} {
		if _, err := sys.run(argv...); err != nil {
			return fmt.Errorf("the service is written to %s but didn't start: %w. Check that systemd runs your user session (systemctl --user status), then run mergepace setup --service again", path, err)
		}
	}
	fmt.Fprintf(sys.out, "Installed the worker as a service (%s) and started it. See what it does with: journalctl --user -u %s -f\n", path, serviceUnit)
	out, err := sys.run("loginctl", "show-user", sys.user, "--property=Linger")
	if lingerOn(out) && err == nil {
		fmt.Fprintln(sys.out, "It starts again when this machine starts.")
		return nil
	}
	fmt.Fprintf(sys.out, "It starts when you log in, not when the machine starts. To start it with the machine, run (it may need an admin): loginctl enable-linger %s\n", sys.user)
	return nil
}

// lingerOn reads `loginctl show-user --property=Linger`.
func lingerOn(out string) bool {
	return strings.TrimSpace(out) == "Linger=yes"
}

// installLaunchd writes and loads the launchd agent (unloading an older
// copy first, so running setup again updates it).
func installLaunchd(sys serviceSys, exe string) error {
	path := filepath.Join(sys.home, "Library", "LaunchAgents", serviceLabel+".plist")
	logs := filepath.Join(sys.home, "Library", "Logs", "mergepace-worker.log")
	if err := os.MkdirAll(filepath.Dir(logs), 0o755); err != nil {
		return err
	}
	if err := writeServiceFile(path, launchdPlist(exe, sys.path, logs)); err != nil {
		return err
	}
	domain := "gui/" + sys.uid
	_, _ = sys.run("launchctl", "bootout", domain+"/"+serviceLabel) // not loaded yet: fine
	// bootout returns before the old job has unloaded, and bootstrap fails
	// ("Input/output error") until it has: try again for a few seconds.
	var err error
	for try := 0; try < launchdTries; try++ {
		if try > 0 {
			sys.sleep(launchdRetry)
		}
		if _, err = sys.run("launchctl", "bootstrap", domain, path); err == nil {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("the service is written to %s but didn't start: %w. Run mergepace setup --service again from a session where you're logged in to this Mac", path, err)
	}
	fmt.Fprintf(sys.out, "Installed the worker as a service (%s) and started it; it starts again when you log in. Its messages go to %s\n", path, logs)
	return nil
}

// writeServiceFile writes b to path through a file beside it, readable
// only by the user (it names where the worker runs, nothing secret).
func writeServiceFile(path, b string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("making %s: %w", filepath.Dir(path), err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(b); err != nil {
		tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// systemdUnit is the user unit that runs `<exe> work` with PATH set to
// path, restarted when it stops.
func systemdUnit(exe, path string) string {
	var b strings.Builder
	b.WriteString("# Written by mergepace setup --service: the Mergepace worker. Run mergepace setup --service again to update it.\n")
	b.WriteString("[Unit]\nDescription=Mergepace worker\nWants=network-online.target\nAfter=network-online.target\n\n")
	b.WriteString("[Service]\n")
	if path != "" {
		b.WriteString("Environment=" + systemdQuote("PATH="+path, false) + "\n")
	}
	b.WriteString("ExecStart=" + systemdQuote(exe, true) + " work\n")
	b.WriteString("Restart=on-failure\nRestartSec=30\n\n")
	b.WriteString("[Install]\nWantedBy=default.target\n")
	return b.String()
}

// systemdQuote quotes s as one word for a unit file: in double quotes,
// with '\' and '"' escaped and '%' doubled (systemd reads %x as a
// specifier); in a command (ExecStart, which reads $X as a variable) '$'
// is doubled too. A line break can't be in a unit's value, so it becomes
// a space.
func systemdQuote(s string, command bool) string {
	r := []string{`\`, `\\`, `"`, `\"`, "%", "%%", "\n", " "}
	if command {
		r = append(r, "$", "$$")
	}
	return `"` + strings.NewReplacer(r...).Replace(s) + `"`
}

// launchdPlist is the launchd agent that runs `<exe> work` with PATH set to
// path when the user logs in, restarted when it stops, its output in logs.
func launchdPlist(exe, path, logs string) string {
	esc := func(s string) string {
		return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
	}
	env := ""
	if path != "" {
		env = "\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>PATH</key>\n\t\t<string>" + esc(path) + "</string>\n\t</dict>\n"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by mergepace setup --service: the Mergepace worker. Run mergepace setup --service again to update it. -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + serviceLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc(exe) + `</string>
		<string>work</string>
	</array>
` + env + `	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>30</integer>
	<key>StandardOutPath</key>
	<string>` + esc(logs) + `</string>
	<key>StandardErrorPath</key>
	<string>` + esc(logs) + `</string>
</dict>
</plist>
`
}
