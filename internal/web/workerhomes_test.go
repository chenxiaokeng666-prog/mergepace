package web

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// #2518: the entrypoint makes any missing agent home first, with the
// root-owned script through sudo -n, and starts the worker even when that
// fails.
func TestEntrypointMakesAgentHomesFirst(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, sudo, want string
	}{
		{"made", `echo "made the home for mpagent-planner: sign it in once"`, "mergepace container: made the home for mpagent-planner"},
		{"fails", `echo "sudo: a password is required" >&2; exit 1`, "mergepace container: couldn't make the missing agent homes (sudo: a password is required)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newEntrypointRun(t)
			// Every mergepace call is logged too, so the log shows what
			// ran first.
			if err := os.Rename(filepath.Join(r.bin, "mergepace"), filepath.Join(r.bin, "mergepace-fake")); err != nil {
				t.Fatal(err)
			}
			r.script("mergepace", `echo "mergepace $*" >>`+shellQuote(r.log)+`
exec `+shellQuote(filepath.Join(r.bin, "mergepace-fake"))+` "$@"
`)
			r.script("sudo", `echo "sudo $*" >>`+shellQuote(r.log)+`
`+tc.sudo+`
`)
			os.Remove(r.log)
			out, _ := r.cmd("ok", "--code", "BCDF-GHJK").CombinedOutput()
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("output: %q, want %q", out, tc.want)
			}
			b, _ := os.ReadFile(r.log)
			log := string(b)
			const call = "sudo -n /usr/local/sbin/mergepace-agent-homes\n"
			if !strings.HasPrefix(log, call) || strings.Count(log, "sudo ") != 1 {
				t.Errorf("log: %q, want %q once, before anything else", log, call)
			}
			if !strings.Contains(log, "setup --server https://mp.example.com/ --code BCDF-GHJK\n") {
				t.Errorf("log: %q, want the container to go on with setup", log)
			}
		})
	}
}

// agentHomesRun is deploy/worker/agent-homes.sh with the agents folder
// and its PATH pointed at a test folder and fakes: stat says the folder's
// owner is FAKE_OWNER (the test can't make root-owned folders), getent
// knows the users the test gives, and chown only logs.
type agentHomesRun struct {
	t      *testing.T
	volume string
	agents string
	script string
	log    string
	users  string
}

func newAgentHomesRun(t *testing.T) *agentHomesRun {
	t.Helper()
	r := newEntrypointRun(t) // skips where the shell scripts can't run
	if _, err := exec.LookPath("stat"); err != nil {
		t.Skip("no stat here")
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "deploy", "worker", "agent-homes.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &agentHomesRun{t: t, volume: filepath.Join(dir, "volume"), log: r.log, users: filepath.Join(dir, "users")}
	h.agents = filepath.Join(h.volume, "agents")
	if err := os.MkdirAll(h.agents, 0o755); err != nil {
		t.Fatal(err)
	}
	const volumeLine = "volume=/home/worker\n"
	s := string(src)
	if !strings.HasPrefix(s, "#!/bin/sh\n") || !strings.Contains(s, volumeLine) || !strings.Contains(s, "agents=$volume/agents\n") {
		t.Fatalf("agent-homes.sh: want its shebang, %q and agents=$volume/agents", volumeLine)
	}
	s = strings.Replace(s, volumeLine, "volume="+h.volume+"\n", 1)
	// stat, getent and chown are shell functions here, not fake programs:
	// a program written just before the script runs it can fail with
	// "text file busy" while a parallel test's fork still holds it open
	// (#3930). A function can't be busy, and it logs what the program would.
	realStat, err := exec.LookPath("stat")
	if err != nil {
		t.Fatal(err)
	}
	fakes := `stat() {
	out=$(` + shellQuote(realStat) + ` "$@") || return $?
	echo "$FAKE_OWNER ${out#* }"
}
getent() {
	[ "$1" = passwd ] || return 2
	grep "^$2:" ` + shellQuote(h.users) + `
}
chown() {
	echo "chown $*" >>` + shellQuote(h.log) + `
}
`
	s = strings.Replace(s, "#!/bin/sh\n", "#!/bin/sh\n"+fakes, 1)
	h.script = filepath.Join(dir, "agent-homes.sh")
	if err := os.WriteFile(h.script, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return h
}

// run runs the script as root would (stat says the owner is owner), with
// the given agent users and their homes, and returns its output and the
// chown calls.
func (h *agentHomesRun) run(owner string, homes map[string]string, args ...string) (string, string, error) {
	h.t.Helper()
	var users strings.Builder
	for u, home := range homes {
		users.WriteString(u + ":x:1001:1001::" + home + ":/bin/sh\n")
	}
	if err := os.WriteFile(h.users, []byte(users.String()), 0o644); err != nil {
		h.t.Fatal(err)
	}
	os.Remove(h.log)
	// Run by sh, not exec'd: the script is never run as a program (#3930).
	c := exec.Command("sh", append([]string{h.script}, args...)...)
	c.Dir = filepath.Dir(h.volume)
	c.Env = []string{"FAKE_OWNER=" + owner, "PATH=/nowhere"}
	out, err := c.CombinedOutput()
	b, _ := os.ReadFile(h.log)
	return string(out), string(b), err
}

func (h *agentHomesRun) home(u string) string { return filepath.Join(h.agents, u) }

// #2518: the script makes a missing agent home, 700 and the user's, and
// leaves everything already there alone: a folder, a file, a link.
func TestAgentHomesMakesOnlyMissingHomes(t *testing.T) {
	t.Parallel()

	h := newAgentHomesRun(t)
	if err := os.Mkdir(h.home("mpagent-builder"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(h.agents), "elsewhere")
	if err := os.Symlink(target, h.home("mpagent-reviewer")); err != nil {
		t.Fatal(err)
	}
	homes := map[string]string{
		"mpagent-builder":  h.home("mpagent-builder"),
		"mpagent-reviewer": h.home("mpagent-reviewer"),
		"mpagent-planner":  h.home("mpagent-planner"),
	}
	out, chowns, err := h.run("0", homes)
	if err != nil {
		t.Fatalf("agent-homes.sh: %v\n%s", err, out)
	}
	if out != "made the home for mpagent-planner: sign it in once, the worker's next lines give the command\n" {
		t.Errorf("output: %q", out)
	}
	if chowns != "chown -h mpagent-planner:mpagent-planner mpagent-planner\n" {
		t.Errorf("chown calls: %q, want only the new home's, by its name in the folder", chowns)
	}
	if fi, err := os.Lstat(h.home("mpagent-planner")); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("the planner's home: %v %v, want a folder with mode 700", fi, err)
	}
	if fi, err := os.Lstat(h.home("mpagent-builder")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("the builder's existing home changed: %v %v", fi, err)
	}
	if fi, err := os.Lstat(h.home("mpagent-reviewer")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the reviewer's link changed: %v %v", fi, err)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("the link was followed: %v", err)
	}

	// A file where the home goes, a user that doesn't exist and a user
	// whose home is elsewhere: nothing is made.
	if err := os.Remove(h.home("mpagent-planner")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.home("mpagent-planner"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, chowns, err = h.run("0", map[string]string{
		"mpagent-planner":  h.home("mpagent-planner"),
		"mpagent-reviewer": "/somewhere/else",
	})
	if err != nil || out != "" || chowns != "" {
		t.Errorf("second run: %v, output %q, chown calls %q: want nothing made", err, out, chowns)
	}
	if fi, err := os.Lstat(h.home("mpagent-planner")); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Errorf("the file where the planner's home goes changed: %v %v", fi, err)
	}
	if _, err := os.Lstat(h.home("mpagent-reviewer")); err != nil {
		t.Errorf("the reviewer's link: %v", err)
	}
}

// #2518: the script refuses an agents folder that isn't root's, one that
// is a link, and any argument, and makes nothing then.
func TestAgentHomesRefuses(t *testing.T) {
	t.Parallel()

	homes := func(h *agentHomesRun) map[string]string {
		return map[string]string{"mpagent-planner": h.home("mpagent-planner")}
	}
	check := func(t *testing.T, h *agentHomesRun, out, chowns string, err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("agent-homes.sh: %v, output %q, want it to fail with %q", err, out, want)
		}
		if chowns != "" {
			t.Errorf("chown calls: %q", chowns)
		}
		if _, err := os.Lstat(h.home("mpagent-planner")); !os.IsNotExist(err) {
			t.Errorf("a home was made: %v", err)
		}
	}

	t.Run("not owned by root", func(t *testing.T) {
		t.Parallel()
		h := newAgentHomesRun(t)
		out, chowns, err := h.run("1000", homes(h))
		check(t, h, out, chowns, err, "isn't owned by root")
	})
	t.Run("a link", func(t *testing.T) {
		t.Parallel()
		h := newAgentHomesRun(t)
		real := h.agents + "-real"
		if err := os.Rename(h.agents, real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, h.agents); err != nil {
			t.Fatal(err)
		}
		out, chowns, err := h.run("0", homes(h))
		check(t, h, out, chowns, err, "isn't a plain folder")
		if _, err := os.Lstat(filepath.Join(real, "mpagent-planner")); !os.IsNotExist(err) {
			t.Errorf("a home was made through the link: %v", err)
		}
	})
	t.Run("no volume", func(t *testing.T) {
		t.Parallel()
		h := newAgentHomesRun(t)
		if err := os.RemoveAll(h.volume); err != nil {
			t.Fatal(err)
		}
		out, chowns, err := h.run("0", homes(h))
		check(t, h, out, chowns, err, "no agent home was made")
	})
	t.Run("a file for the agents folder", func(t *testing.T) {
		t.Parallel()
		h := newAgentHomesRun(t)
		if err := os.Remove(h.agents); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(h.agents, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, chowns, err := h.run("0", homes(h))
		if err == nil || !strings.Contains(out, "no agent home was made") || chowns != "" {
			t.Errorf("agent-homes.sh: %v, output %q, chown calls %q: want it to fail and make nothing", err, out, chowns)
		}
	})
	t.Run("arguments", func(t *testing.T) {
		t.Parallel()
		h := newAgentHomesRun(t)
		out, chowns, err := h.run("0", homes(h), "mpagent-planner")
		check(t, h, out, chowns, err, "takes no arguments")
	})
}

// #2518: the worker may run exactly the root-owned script, with no
// arguments, and the image still runs as worker; after its cd the script
// names nothing in the volume by an absolute path.
func TestWorkerImageAgentHomes(t *testing.T) {
	t.Parallel()

	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "worker", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	file := string(b)
	for _, want := range []string{
		"COPY --chmod=755 agent-homes.sh /usr/local/sbin/mergepace-agent-homes\n",
		`printf 'worker ALL=(root) NOPASSWD: /usr/local/sbin/mergepace-agent-homes ""\n' > /etc/sudoers.d/mergepace-agent-homes`,
		"chmod 440 /etc/sudoers.d/mergepace-agent-homes",
		"chown root:root /usr/local/sbin/mergepace-agent-homes",
		"\nUSER worker\n",
	} {
		if !strings.Contains(file, want) {
			t.Errorf("Dockerfile: want %q", want)
		}
	}
	if i, j := strings.Index(file, "/etc/sudoers.d/mergepace-agent-homes"), strings.LastIndex(file, "visudo -c"); i < 0 || j < i {
		t.Error("Dockerfile: visudo -c must check the agent homes sudo rule")
	}

	src, err := os.ReadFile(filepath.Join("..", "..", "deploy", "worker", "agent-homes.sh"))
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(src), `cd -P "$agents"`)
	if !ok {
		t.Fatal(`agent-homes.sh: want cd -P "$agents"`)
	}
	// Outside messages and the home comparison, nothing after the cd may
	// reach into the volume by path: only names relative to the folder.
	for _, line := range strings.Split(after, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || strings.Contains(line, "fail ") || strings.HasPrefix(line, "[ \"$userhome\"") || strings.HasPrefix(line, "[ \"$(pwd -P)\"") {
			continue
		}
		if regexp.MustCompile(`/home/worker|\$agents|\$userhome|\$volume`).MatchString(line) && !strings.HasPrefix(line, "userhome=") {
			t.Errorf("agent-homes.sh: %q uses a path under the volume after the cd", line)
		}
	}
}

// #5844: a volume that starts empty (container services that don't copy
// the image's files into it) becomes the worker's home as in the image:
// the worker's, 711, with the root-owned agents folder and every agent
// home, said in one line.
func TestAgentHomesFillsAnEmptyVolume(t *testing.T) {
	t.Parallel()

	h := newAgentHomesRun(t)
	if err := os.Remove(h.agents); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h.volume, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(h.volume, "lost+found"), 0o700); err != nil {
		t.Fatal(err)
	}
	homes := map[string]string{
		"mpagent-builder":  h.home("mpagent-builder"),
		"mpagent-reviewer": h.home("mpagent-reviewer"),
		"mpagent-planner":  h.home("mpagent-planner"),
	}
	out, chowns, err := h.run("0", homes)
	if err != nil {
		t.Fatalf("agent-homes.sh: %v\n%s", err, out)
	}
	if out != "the volume was empty, so it was filled as in the image (the worker's home and the agent homes); the agent's tool installs next.\n" {
		t.Errorf("output: %q, want one line", out)
	}
	if !strings.HasPrefix(chowns, "chown -h worker:worker .\n") || strings.Count(chowns, "chown ") != 4 {
		t.Errorf("chown calls: %q, want the volume made the worker's, then the three homes", chowns)
	}
	if fi, err := os.Stat(h.volume); err != nil || fi.Mode().Perm() != 0o711 {
		t.Errorf("the volume: %v %v, want mode 711", fi, err)
	}
	if fi, err := os.Lstat(h.agents); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o755 {
		t.Errorf("the agents folder: %v %v, want a folder with mode 755", fi, err)
	}
	for u := range homes {
		if fi, err := os.Lstat(h.home(u)); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s's home: %v %v, want a folder with mode 700", u, fi, err)
		}
	}

	// A volume in use that lacks only the agents folder keeps its owner
	// and mode, and gets the folder and homes, each said as before.
	h = newAgentHomesRun(t)
	if err := os.Remove(h.agents); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(h.volume, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.volume, ".profile"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, chowns, err = h.run("0", map[string]string{"mpagent-planner": h.home("mpagent-planner")})
	if err != nil || out != "made the home for mpagent-planner: sign it in once, the worker's next lines give the command\n" {
		t.Errorf("a volume in use: %v, output %q", err, out)
	}
	if chowns != "chown -h mpagent-planner:mpagent-planner mpagent-planner\n" {
		t.Errorf("a volume in use: chown calls %q, want only the new home's", chowns)
	}
	if fi, err := os.Stat(h.volume); err != nil || fi.Mode().Perm() != 0o750 {
		t.Errorf("a volume in use changed: %v %v", fi, err)
	}
}

// keysRun is an entrypointRun whose sudo does nothing, started with the
// environment the test adds (e.g. MERGEPACE_KEYS_FILE).
func keysRun(t *testing.T) *entrypointRun {
	t.Helper()
	r := newEntrypointRun(t)
	r.script("sudo", "exit 0\n")
	return r
}

// start runs the container once with env added and returns its output and
// what the fake logged.
func (r *entrypointRun) start(env []string, setup string, args ...string) (out, log string) {
	r.t.Helper()
	os.Remove(r.log)
	c := r.cmd(setup, args...)
	c.Env = append(c.Env, env...)
	b, _ := c.CombinedOutput()
	l, _ := os.ReadFile(r.log)
	return string(b), strings.ReplaceAll(string(l), "\n", ";")
}

// keysFile writes a keys file as --print-keys makes it, in a folder with
// mode dirMode, the file with mode fileMode; expires is the builder key's
// year.
func keysFile(t *testing.T, dirMode, fileMode os.FileMode, year string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "keys")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "keys.json")
	body := `{"work.json":{"agent":"claude"},"worker-builder.json":{"server":"https://mp.example.com","token":"mpt_FROMFILE","role":"builder","expires":"` + year + `-01-02T03:04:05Z"}}`
	if err := os.WriteFile(path, []byte(body), fileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, fileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, dirMode); err != nil {
		t.Fatal(err)
	}
	return path
}

// openPath makes every folder above the keys folder of path that the test
// made open to everyone (755), and skips when one above them is closed
// anyway (then no file under it could be open to the agent users).
func openPath(t *testing.T, path string) {
	t.Helper()
	tmp := filepath.Clean(os.TempDir())
	for d := filepath.Dir(filepath.Dir(path)); d != tmp && d != "/"; d = filepath.Dir(d) {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for d := tmp; ; d = filepath.Dir(d) {
		fi, err := os.Stat(d)
		if err != nil {
			t.Skip(err)
		}
		if fi.Mode().Perm()&0o001 == 0 {
			t.Skipf("%s is closed to others, so no file under it is open", d)
		}
		if d == "/" {
			break
		}
	}
}

// #5844: with a keys file only the worker can read, a fresh container on
// an empty volume starts the worker without a code: the keys go into the
// volume (600) and the worker's folders are made as in the image.
func TestEntrypointKeysFromAFile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name              string
		dirMode, fileMode os.FileMode
	}{
		{"the file is the worker's alone", 0o755, 0o600},
		{"its folder is the worker's alone", 0o700, 0o644},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := keysRun(t)
			file := keysFile(t, tc.dirMode, tc.fileMode, "2099")
			if tc.dirMode == 0o755 {
				openPath(t, file)
			}
			out, log := r.start([]string{"MERGEPACE_KEYS_FILE=" + file}, "fail")
			if log != "work;" {
				t.Errorf("log %q, want the worker started without setup\n%s", log, out)
			}
			if !strings.Contains(out, "mergepace container: using the keys in "+file+".") {
				t.Errorf("output: %q", out)
			}
			if strings.Contains(out, "mpt_FROMFILE") {
				t.Errorf("the key is shown: %q", out)
			}
			cfg := filepath.Join(r.home, ".config", "mergepace")
			for name, want := range map[string]string{"worker-builder.json": "mpt_FROMFILE", "work.json": `"agent": "claude"`} {
				p := filepath.Join(cfg, name)
				b, err := os.ReadFile(p)
				fi, _ := os.Stat(p)
				if err != nil || !strings.Contains(string(b), want) || fi.Mode().Perm() != 0o600 {
					t.Errorf("%s: %v %q %v, want %q with mode 600", name, err, b, fi, want)
				}
			}
			for d, mode := range map[string]os.FileMode{".config": 0o700, ".config/mergepace": 0o700, ".cache": 0o700, ".local": 0o755, ".local/bin": 0o755} {
				if fi, err := os.Stat(filepath.Join(r.home, d)); err != nil || fi.Mode().Perm() != mode {
					t.Errorf("~/%s: %v %v, want mode %o", d, fi, err, mode)
				}
			}
		})
	}
}

// #5844: a keys file the agent users could read, one that's missing, one
// the worker can't read and one that isn't a keys file are not used: the
// container says what to do and starts as without it (here: with its code).
// Keys from a file that have expired make it wait, without the code.
func TestEntrypointKeysFileRefused(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		file func(t *testing.T) string
		want string
	}{
		{"open to the agents", func(t *testing.T) string {
			f := keysFile(t, 0o755, 0o644, "2099")
			openPath(t, f)
			return f
		}, "isn't used, because the agent users could read it: mount it in /etc/mergepace-worker"},
		{"open to its group", func(t *testing.T) string {
			f := keysFile(t, 0o750, 0o640, "2099")
			openPath(t, f)
			return f
		}, "isn't used, because the agent users could read it"},
		{"missing", func(t *testing.T) string { return filepath.Join(t.TempDir(), "nothing.json") },
			"there's no keys file at"},
		{"unreadable", func(t *testing.T) string {
			if os.Geteuid() == 0 {
				t.Skip("root reads any file")
			}
			return keysFile(t, 0o700, 0o000, "2099")
		}, "the worker can't read the keys file"},
		{"not a keys file", func(t *testing.T) string {
			f := keysFile(t, 0o700, 0o600, "2099")
			if err := os.WriteFile(f, []byte(`{"../evil.json":{}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			return f
		}, "isn't one made with mergepace-entrypoint --print-keys"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := keysRun(t)
			file := tc.file(t)
			out, log := r.start([]string{"MERGEPACE_KEYS_FILE=" + file}, "ok", "--code", "BCDF-GHJK")
			if !strings.Contains(out, tc.want) || !strings.Contains(out, "Starting without it.") {
				t.Errorf("output %q, want %q", out, tc.want)
			}
			if log != "setup --server https://mp.example.com/ --code BCDF-GHJK;" {
				t.Errorf("log %q, want today's start with the code", log)
			}
			if b, err := os.ReadFile(filepath.Join(r.home, ".config", "mergepace", "worker-builder.json")); err == nil && strings.Contains(string(b), "mpt_FROMFILE") {
				t.Error("the refused file's keys were put in the volume")
			}
			if _, err := os.Stat(filepath.Join(r.home, ".config", "evil.json")); err == nil {
				t.Error("a name from the file was written outside the keys folder")
			}
		})
	}

	t.Run("expired", func(t *testing.T) {
		t.Parallel()
		r := keysRun(t)
		file := keysFile(t, 0o700, 0o600, "2020")
		out, log := r.start([]string{"MERGEPACE_KEYS_FILE=" + file}, "ok", "--code", "BCDF-GHJK")
		if log != "waiting;" {
			t.Errorf("log %q, want it to wait without sending the code", log)
		}
		if !strings.Contains(out, "the keys in "+file+" have expired") || !strings.Contains(out, "save its keys in the secret again") {
			t.Errorf("output %q", out)
		}
	})
}

// #5844: --print-keys prints the keys and settings as one JSON object for
// the secret store, which a fresh container then starts from; it prints
// nothing without working keys.
func TestEntrypointPrintKeys(t *testing.T) {
	t.Parallel()

	r := keysRun(t)
	if out, _ := r.start(nil, "ok", "--print-keys"); !strings.Contains(out, "has no working keys to print") || strings.Contains(out, "{") {
		t.Errorf("no keys yet: %q", out)
	}
	if _, log := r.start(nil, "ok", "--code", "BCDF-GHJK"); log != "setup --server https://mp.example.com/ --code BCDF-GHJK;" {
		t.Fatalf("setup: %q", log)
	}
	cfg := filepath.Join(r.home, ".config", "mergepace")
	if err := os.WriteFile(filepath.Join(cfg, "work.json"), []byte(`{"agent":"claude"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := r.cmd("ok", "--print-keys")
	keys, err := c.Output()
	if err != nil {
		t.Fatalf("--print-keys: %v", err)
	}
	var got map[string]map[string]any
	if err := json.Unmarshal(keys, &got); err != nil || len(got) != 2 || got["work.json"]["agent"] != "claude" || got["worker-builder.json"]["token"] != "t" {
		t.Fatalf("--print-keys: %v %s", err, keys)
	}
	if _, err := os.Stat(filepath.Join(cfg, "code-used")); err != nil {
		t.Fatal(err)
	}

	// A fresh container on an empty volume starts from what it printed.
	dir := filepath.Join(t.TempDir(), "secret")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "keys.json")
	if err := os.WriteFile(file, keys, 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := keysRun(t)
	if out, log := fresh.start([]string{"MERGEPACE_KEYS_FILE=" + file}, "fail"); log != "work;" {
		t.Errorf("fresh container: log %q\n%s", log, out)
	}
}

// cloudRunRun is deploy/worker/cloud-run.sh with a fake docker, gcloud and
// sleep: each call is logged in calls, one per line, and what a call reads
// from its input in input. FAKE_KEYS_WORK says whether the container's keys
// work; FAKE_SECRETS lists the secrets that exist already; FAKE_IMAGE is the
// container's image (an Artifact Registry one when unset); FAKE_POOLS is
// where gcloud has worker pools: beta (when unset), ga or none;
// FAKE_IAM_FAILS is how many secret bindings are refused first.
type cloudRunRun struct {
	t                 *testing.T
	bin, calls, input string
}

func newCloudRunRun(t *testing.T) *cloudRunRun {
	t.Helper()
	r := newEntrypointRun(t) // skips where the shell scripts can't run
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash here")
	}
	jq, _ := exec.LookPath("jq")
	c := &cloudRunRun{t: t, bin: r.bin, calls: r.log, input: r.log + ".input"}
	os.Remove(filepath.Join(c.bin, "mergepace"))
	r.script("docker", `
echo "docker $*" >>`+shellQuote(c.calls)+`
case "$1 $2" in
"exec mergepace-worker")
	shift 2
	case "$*" in
	"mergepace work --print --json")
		printf '{"agent":"claude","key_env":"FAKE_API_KEY","keys":["builder"],"keys_work":%s}\n' "$FAKE_KEYS_WORK" ;;
	"mergepace-entrypoint --print-keys")
		[ ! -t 1 ] || exit 2
		echo '{"worker-builder.json":{"token":"mpt_SECRETKEY"}}' ;;
	*) exit 1 ;;
	esac ;;
"exec -i") shift 4; exec `+shellQuote(jq)+` "$@" ;;
"inspect -f") echo "${FAKE_IMAGE:-europe-docker.pkg.dev/acme/mp/worker:1}" ;;
"rm -f") ;;
*) exit 1 ;;
esac
`)
	r.script("gcloud", `
echo "gcloud $*" >>`+shellQuote(c.calls)+`
case "$*" in
*--data-file=-*) { echo "${*%% --*}:"; cat; echo; } >>`+shellQuote(c.input)+` ;;
"secrets describe "*) case " $FAKE_SECRETS " in *" $3 "*) ;; *) exit 1 ;; esac ;;
"iam service-accounts describe "*) exit 1 ;;
"config get-value project") echo acme-project ;;
"run worker-pools --help") [ "$FAKE_POOLS" = ga ] || exit 2 ;;
"beta run worker-pools --help") [ "$FAKE_POOLS" != none ] || exit 1 ;;
"secrets add-iam-policy-binding "*)
	n=$(cat `+shellQuote(c.calls+".iam")+` 2>/dev/null || echo 0)
	echo $((n+1)) >`+shellQuote(c.calls+".iam")+`
	[ "$n" -ge "${FAKE_IAM_FAILS:-0}" ] || exit 1 ;;
esac
exit 0
`)
	r.script("sleep", `echo "sleep $*" >>`+shellQuote(c.calls))
	return c
}

// run runs the script with env added, its input not a terminal.
func (c *cloudRunRun) run(env ...string) (out, calls, input string, err error) {
	c.t.Helper()
	os.Remove(c.calls)
	os.Remove(c.calls + ".iam")
	os.Remove(c.input)
	cmd := exec.Command("bash", filepath.Join("..", "..", "deploy", "worker", "cloud-run.sh"))
	cmd.Env = append([]string{"PATH=" + c.bin + ":" + os.Getenv("PATH"), "HOME=" + c.t.TempDir()}, env...)
	b, err := cmd.CombinedOutput()
	cl, _ := os.ReadFile(c.calls)
	in, _ := os.ReadFile(c.input)
	return string(b), string(cl), string(in), err
}

// #5844: the Cloud Run script saves the container's keys and the agent's
// API key in the secret store through their input only (never on a command
// line), lets the worker's own account read just those, mounts the keys in
// the folder only the worker can open, runs one always-on instance of the
// same image, and removes the container here.
func TestWorkerCloudRunScript(t *testing.T) {
	t.Parallel()

	c := newCloudRunRun(t)
	out, calls, input, err := c.run("FAKE_KEYS_WORK=true", "FAKE_SECRETS=", "FAKE_API_KEY=sk-SAMPLEKEY")
	if err != nil {
		t.Fatalf("cloud-run.sh: %v\n%s\ncalls:\n%s", err, out, calls)
	}
	for _, secret := range []string{"mpt_SECRETKEY", "sk-SAMPLEKEY"} {
		if strings.Contains(calls, secret) || strings.Contains(out, secret) {
			t.Errorf("%s is on a command line or in the output:\n%s\n%s", secret, calls, out)
		}
		if !strings.Contains(input, secret) {
			t.Errorf("%s wasn't saved through the input:\n%s", secret, input)
		}
	}
	if !strings.Contains(input, "create mergepace-worker-keys:\n{\"worker-builder.json\"") || !strings.Contains(input, "create mergepace-worker-agent-key:\nsk-SAMPLEKEY\n") {
		t.Errorf("secrets: %q", input)
	}
	for _, want := range []string{
		"gcloud secrets add-iam-policy-binding mergepace-worker-keys --member serviceAccount:mergepace-worker@acme-project.iam.gserviceaccount.com --role roles/secretmanager.secretAccessor",
		"gcloud secrets add-iam-policy-binding mergepace-worker-agent-key --member serviceAccount:mergepace-worker@acme-project.iam.gserviceaccount.com --role roles/secretmanager.secretAccessor",
		"gcloud beta run worker-pools deploy mergepace-worker --project acme-project --region us-central1 --image europe-docker.pkg.dev/acme/mp/worker:1 --service-account mergepace-worker@acme-project.iam.gserviceaccount.com --scaling 1 --cpu 2 --memory 4Gi " +
			"--set-secrets /etc/mergepace-worker/keys/keys.json=mergepace-worker-keys:latest,FAKE_API_KEY=mergepace-worker-agent-key:latest --set-env-vars MERGEPACE_KEYS_FILE=/etc/mergepace-worker/keys/keys.json\n",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("calls: want %q in\n%s", want, calls)
		}
	}
	if !strings.HasSuffix(calls, "docker rm -f mergepace-worker\n") || strings.Index(calls, "worker-pools deploy") > strings.Index(calls, "docker rm -f") {
		t.Errorf("the container here should be removed last, after the deploy:\n%s", calls)
	}

	// Again, with the secrets there and no key given: new keys, the agent's
	// key kept, nothing asked.
	out, calls, input, err = c.run("FAKE_KEYS_WORK=true", "FAKE_SECRETS=mergepace-worker-keys mergepace-worker-agent-key")
	if err != nil || !strings.Contains(input, "versions add mergepace-worker-keys") || strings.Contains(input, "agent-key") {
		t.Errorf("again: %v, input %q\n%s", err, input, out)
	}

	// No agent key anywhere and no terminal to ask on: it stops before
	// any deploy and says what to set.
	out, calls, _, err = c.run("FAKE_KEYS_WORK=true", "FAKE_SECRETS=")
	if err == nil || !strings.Contains(out, "Stopped: set FAKE_API_KEY to your agent's API key") || strings.Contains(calls, "deploy") || strings.Contains(calls, "docker rm") {
		t.Errorf("no key: %v\n%s\n%s", err, out, calls)
	}

	// Keys that don't work: nothing is saved or started.
	out, calls, _, err = c.run("FAKE_KEYS_WORK=false", "FAKE_SECRETS=", "FAKE_API_KEY=sk-SAMPLEKEY")
	if err == nil || !strings.Contains(out, "has no working keys yet: press Approve") || strings.Contains(calls, "gcloud secrets") || strings.Contains(calls, "deploy") {
		t.Errorf("no working keys: %v\n%s\n%s", err, out, calls)
	}
}

// #5875: the Cloud Run script stops before it saves anything when Cloud Run
// can't pull the image or gcloud has no worker pools, saying what to do;
// takes the image from IMAGE; uses gcloud's GA worker pools when there are
// some; and tries a refused secret binding again while a new account
// reaches IAM.
func TestWorkerCloudRunScriptChecks(t *testing.T) {
	t.Parallel()

	c := newCloudRunRun(t)
	base := []string{"FAKE_KEYS_WORK=true", "FAKE_SECRETS=", "FAKE_API_KEY=sk-SAMPLEKEY"}
	saved := func(calls string) bool {
		return strings.Contains(calls, "gcloud services") || strings.Contains(calls, "gcloud secrets") || strings.Contains(calls, "deploy") || strings.Contains(calls, "docker rm")
	}

	// An image Cloud Run can't pull: the lines that copy it to Artifact
	// Registry, and nothing saved.
	out, calls, _, err := c.run(append(base, "FAKE_IMAGE=ghcr.io/acme/mergepace-worker:1")...)
	if err == nil || !strings.Contains(out, "Stopped: Cloud Run can't pull ghcr.io/acme/mergepace-worker:1") ||
		!strings.Contains(out, "docker tag ghcr.io/acme/mergepace-worker:1 us-central1-docker.pkg.dev/acme-project/mergepace/mergepace-worker:latest\n") ||
		!strings.Contains(out, "IMAGE=us-central1-docker.pkg.dev/acme-project/mergepace/mergepace-worker:latest bash cloud-run.sh") || saved(calls) {
		t.Errorf("ghcr.io image: %v\n%s\n%s", err, out, calls)
	}
	for _, image := range []string{"mergepace/worker:1", "docker.io/mergepace/worker:1", "gcr.io/acme/worker:1", "eu.gcr.io/acme/worker", "us-docker.pkg.dev/acme/mp/worker"} {
		if out, calls, _, err := c.run(append(base, "FAKE_IMAGE="+image)...); err != nil || !strings.Contains(calls, "--image "+image+" ") {
			t.Errorf("%s: %v\n%s\n%s", image, err, out, calls)
		}
	}
	// IMAGE wins over the container's image.
	if out, calls, _, err := c.run(append(base, "FAKE_IMAGE=ghcr.io/acme/w", "IMAGE=us-docker.pkg.dev/acme/mp/w:2")...); err != nil || !strings.Contains(calls, "--image us-docker.pkg.dev/acme/mp/w:2 ") {
		t.Errorf("IMAGE: %v\n%s\n%s", err, out, calls)
	}

	// No worker pools in this gcloud: how to get them, and nothing saved.
	out, calls, _, err = c.run(append(base, "FAKE_POOLS=none")...)
	if err == nil || !strings.Contains(out, "Stopped: this gcloud has no Cloud Run worker pools: run gcloud components install beta") || saved(calls) {
		t.Errorf("no worker pools: %v\n%s\n%s", err, out, calls)
	}
	// GA worker pools: used without beta.
	out, calls, _, err = c.run(append(base, "FAKE_POOLS=ga")...)
	if err != nil || !strings.Contains(calls, "\ngcloud run worker-pools deploy mergepace-worker ") || strings.Contains(calls, "beta run worker-pools deploy") {
		t.Errorf("GA worker pools: %v\n%s\n%s", err, out, calls)
	}

	// A new account IAM doesn't know yet: tried again after a wait.
	out, calls, _, err = c.run(append(base, "FAKE_IAM_FAILS=2")...)
	if err != nil || strings.Count(calls, "add-iam-policy-binding mergepace-worker-keys ") != 3 || strings.Count(calls, "sleep 5\n") != 2 || !strings.Contains(calls, "worker-pools deploy") {
		t.Errorf("IAM catching up: %v\n%s\n%s", err, out, calls)
	}
	// Refused every time: stops before the deploy, saying what to do.
	out, calls, _, err = c.run(append(base, "FAKE_IAM_FAILS=99")...)
	if err == nil || !strings.Contains(out, "run this again in a minute") || strings.Count(calls, "add-iam-policy-binding") != 6 || strings.Contains(calls, "deploy") || strings.Contains(calls, "docker rm") {
		t.Errorf("IAM refusing: %v\n%s\n%s", err, out, calls)
	}
}

// #5844: the image has the folder for the keys file, open only to the
// worker, and the Cloud Run script, which mounts the keys in it.
func TestWorkerImageKeysFolder(t *testing.T) {
	t.Parallel()

	b, err := os.ReadFile(filepath.Join("..", "..", "deploy", "worker", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"RUN install -d -o worker -g worker -m 700 /etc/mergepace-worker\n",
		"COPY --chmod=644 cloud-run.sh /usr/local/share/mergepace/cloud-run.sh\n",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("Dockerfile: want %q", want)
		}
	}
	s, err := os.ReadFile(filepath.Join("..", "..", "deploy", "worker", "cloud-run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(s), "\nKEYS_FILE=/etc/mergepace-worker/keys/keys.json\n") {
		t.Error("cloud-run.sh: want the keys file in /etc/mergepace-worker")
	}
}
