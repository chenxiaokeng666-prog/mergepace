package web

// The server serves its own worker (#1069, design: docs/design/launch,
// "One command (setup code)", "The server serves its own worker"):
//
//   - GET /install: a short POSIX shell script that downloads the CLI for
//     the machine, checks it against SHA256SUMS (whose hash the copied line
//     passes in), installs it to ~/.local/bin and runs `mergepace setup`;
//   - GET /download/mergepace-<os>-<arch>: the CLI from the server's own
//     build;
//   - GET /download/SHA256SUMS: the sums of those builds.
//
// installLine builds the one line the Agents screen gives people to copy,
// with the script's hash and the sums' hash filled in.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// installPlatforms are the machines /download serves a build for, as
// <os>-<arch> (Go's names, which the script maps uname's to). Anything
// else is a plain 404.
var installPlatforms = []string{"darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64"}

// installScriptName is what the copied line saves the script as.
const installScriptName = "mergepace-install.sh"

// installDownloads finds and hashes the builds /download serves. Builds
// don't change while the server runs, so the sums are worked out once.
type installDownloads struct {
	mu   sync.Mutex
	done bool
	// files: download name → path on disk; sums: the SHA256SUMS file.
	files map[string]string
	sums  []byte
}

// downloadDir is where GET /download looks for mergepace-<os>-<arch>
// builds: Server.Downloads, or else the folder of the server's own program.
func (s *Server) downloadDir() string {
	if s.Downloads != "" {
		return s.Downloads
	}
	if self := s.selfProgram(); self != "" {
		return filepath.Dir(self)
	}
	return ""
}

// selfProgram is the path of the server's own program ("" when unknown).
func (s *Server) selfProgram() string {
	if s.downloadSelf != "" {
		return s.downloadSelf
	}
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return p
}

// installFiles lists the builds there are, by download name, and the
// SHA256SUMS file listing them. A build for this server's own machine is
// always there: without a mergepace-<os>-<arch> file for it, the server's
// own program is served under that name.
func (s *Server) installFiles() (map[string]string, []byte, error) {
	d := &s.downloads
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.done {
		return d.files, d.sums, nil
	}
	files := map[string]string{}
	dir := s.downloadDir()
	for _, p := range installPlatforms {
		if dir == "" {
			break
		}
		path := filepath.Join(dir, "mergepace-"+p)
		if fi, err := os.Stat(path); err == nil && fi.Mode().IsRegular() {
			files["mergepace-"+p] = path
		}
	}
	own := "mergepace-" + runtime.GOOS + "-" + runtime.GOARCH
	if _, ok := files[own]; !ok && installPlatform(runtime.GOOS+"-"+runtime.GOARCH) {
		if self := s.selfProgram(); self != "" {
			files[own] = self
		}
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	var sums strings.Builder
	for _, name := range names {
		sum, err := fileSum(files[name])
		if err != nil {
			// An unreadable build isn't offered: it answers 404 like a
			// missing one, and the others still download.
			s.Log.Warn("a build can't be read, so it isn't served", "file", name, "err", err)
			delete(files, name)
			continue
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, name)
	}
	d.files, d.sums, d.done = files, []byte(sums.String()), true
	return d.files, d.sums, nil
}

func installPlatform(p string) bool {
	for _, q := range installPlatforms {
		if p == q {
			return true
		}
	}
	return false
}

// fileSum is a file's SHA-256 in hex.
func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sum256(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// noBuildText is the 404 for a build this server can't offer.
func noBuildText(name string) string {
	return "This server has no build for " + strings.TrimPrefix(name, "mergepace-") + ". GET /download/SHA256SUMS lists the ones it has; ask whoever runs this server to add it."
}

// download serves GET /download/{file}: a build, or SHA256SUMS.
func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if name != "SHA256SUMS" && !(strings.HasPrefix(name, "mergepace-") && installPlatform(strings.TrimPrefix(name, "mergepace-"))) {
		http.Error(w, "There's no download with this name. Builds are named mergepace-<os>-<arch>, e.g. mergepace-linux-amd64.", http.StatusNotFound)
		return
	}
	files, sums, err := s.installFiles()
	if err != nil {
		s.Log.Error("reading the downloads", "err", err)
		http.Error(w, "Mergepace can't read its downloads just now. Try again in a minute; if it keeps failing, tell whoever runs this server.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	if name == "SHA256SUMS" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(sums)
		return
	}
	path, ok := files[name]
	if !ok {
		http.Error(w, noBuildText(name), http.StatusNotFound)
		return
	}
	if ok, wait := s.limits().downloads.allow(s.clientAddr(r), s.Now()); !ok {
		w.Header().Set("Retry-After", retryAfter(wait))
		http.Error(w, msgTooManyDownloads, http.StatusTooManyRequests)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		s.Log.Warn("a build can't be opened", "file", name, "err", err)
		http.Error(w, noBuildText(name), http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	// Streamed, with no Content-Length: a build is tens of MiB, and hosts
	// that cap a whole answer (Cloud Run's 32 MiB) answer 500 to one sent
	// in one piece. The sum in SHA256SUMS keeps the download safe.
	if _, err := io.Copy(w, f); err != nil {
		s.Log.Warn("a download stopped part way", "file", name, "err", err)
	}
}

// safeServer is what an address put in the script may contain: a scheme,
// a host (name, IPv4 or [IPv6]) with an optional port, and a plain path.
// Nothing a shell treats specially inside single quotes or double quotes.
var safeServer = regexp.MustCompile(`^https?://[A-Za-z0-9.\-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~\-/]*)?$|^https?://\[[0-9A-Fa-f:.]+\](:[0-9]{1,5})?(/[A-Za-z0-9._~\-/]*)?$`)

// installServer is the address the script downloads from and signs in to:
// MERGEPACE_PUBLIC_URL when set, so the script (and so its hash) is the
// same whichever address a request came in on; otherwise the address r
// came in on. It refuses plain http except for this computer, and anything
// that isn't a plain address.
func (s *Server) installServer(r *http.Request) (string, error) {
	server := strings.TrimRight(s.PublicURL, "/")
	if server == "" {
		scheme := "http"
		if s.requestHTTPS(r) {
			scheme = "https"
		}
		server = scheme + "://" + r.Host
	}
	if !safeServer.MatchString(server) {
		return "", errors.New("This server's address isn't a plain https address, so it can't be put in the install script. Whoever runs the server sets MERGEPACE_PUBLIC_URL to it, e.g. https://mergepace.example.com.")
	}
	u, err := url.Parse(server)
	if err != nil {
		return "", errors.New("This server's address can't be read. Whoever runs the server sets MERGEPACE_PUBLIC_URL to it, e.g. https://mergepace.example.com.")
	}
	if u.Scheme != "https" && !localHost(u.Host) {
		return "", errors.New("The install script is only served over https, so nobody on the way can change it. Use this server's https address; whoever runs the server sets MERGEPACE_PUBLIC_URL to it.")
	}
	return server, nil
}

// requestHTTPS reports whether r reached Mergepace over https: directly, or
// through a proxy that says so (X-Forwarded-Proto), or through one in front
// of a public https address that doesn't say it came over plain http.
func (s *Server) requestHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	switch strings.ToLower(r.Header.Get("X-Forwarded-Proto")) {
	case "https":
		return true
	case "http":
		return false
	}
	return strings.HasPrefix(strings.ToLower(s.PublicURL), "https://")
}

// install serves GET /install: the script, over https only (plain http
// only at localhost).
func (s *Server) install(w http.ResponseWriter, r *http.Request) {
	if !s.requestHTTPS(r) && !localHost(r.Host) {
		http.Error(w, "The install script is only served over https, so nobody on the way can change it. Use https:// in the address.", http.StatusForbidden)
		return
	}
	server, err := s.installServer(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	io.WriteString(w, installScript(server))
}

// installCode is what a setup code passed on the line may look like (the
// device-code alphabet, with its dash; checked again by the server).
var installCode = regexp.MustCompile(`^[A-Z]{4}-?[A-Z]{4}$`)

// installLine is the one line to copy on a computer or server: download
// the script, check its hash, run it with the sums' hash and the setup
// code (and --service when the person ticked it). The line is the same on
// every machine (#1886). It is for the signed-in screen (part 2 of #640), whose request r gives the
// server's address: the hashes are the ones this server serves.
func (s *Server) installLine(r *http.Request, code string, service bool) (string, error) {
	server, err := s.installServer(r)
	if err != nil {
		return "", err
	}
	_, sums, err := s.installFiles()
	if err != nil {
		return "", err
	}
	if code != "" && !installCode.MatchString(code) {
		return "", errors.New("setup code isn't in the form BCDF-GHJK")
	}
	return installCommand(server, sum256([]byte(installScript(server))), sum256(sums), code, service), nil
}

// installCheck checks the script's hash on any machine: sha256sum where
// it works (Linux), otherwise shasum (macOS). It keeps the line it is given
// so the second tool gets it too, hides both tools' own output, and says
// in plain words what happened when neither matches, or, when neither tool
// is installed, what to install (as the script does). It fails closed: a
// wrong hash fails both, and with neither installed it fails. It has no
// " && " (the screen splits the line into steps there) and no single
// quotes (people put lines in them, e.g. ssh host '...').
const installCheck = `(read -r l; command -v sha256sum >/dev/null 2>&1 || command -v shasum >/dev/null 2>&1 || { echo "` + installNoSumTool + `" >&2; exit 1; }; echo "$l" | sha256sum -c - >/dev/null 2>&1 || echo "$l" | shasum -a 256 -c - >/dev/null 2>&1 || { echo "The download did not match, so nothing was run. Run the line again." >&2; exit 1; })`

// installNoSumTool is what the line says when neither sha256sum nor shasum
// is installed: running it again wouldn't help. No single quotes (installCheck).
const installNoSumTool = "Neither sha256sum nor shasum is installed, so the download could not be checked and nothing was run. Install one, then run the line again."

// installCommand puts the line together from its parts. The line is the
// same on every machine (see installLine).
func installCommand(server, scriptSum, sumsSum, code string, service bool) string {
	line := fmt.Sprintf(`curl -fsSL %s/install -o %s && echo "%s  %s" | %s && sh %s --sums %s`,
		server, installScriptName, scriptSum, installScriptName, installCheck, installScriptName, sumsSum)
	if code != "" {
		line += " --code " + code
	}
	if service {
		line += " --service"
	}
	return line
}

// installScript is the script GET /install serves for server. It must
// stay the same for the same server (the copied line carries its hash).
func installScript(server string) string {
	return strings.ReplaceAll(installScriptText, "@SERVER@", server)
}

// installScriptText: POSIX sh, no bashisms. @SERVER@ is a plain address
// (safeServer), put in single quotes.
const installScriptText = `#!/bin/sh
# Installs the Mergepace worker from @SERVER@ into ~/.local/bin (no sudo),
# then runs "mergepace setup". Copy the whole line from Mergepace's Agents
# screen: it checks this script's hash and passes --sums, the hash of the
# list of builds this server showed you, so every file is checked.
set -eu

server='@SERVER@'
sums=''
code=''
service=''

fail() {
	echo "mergepace install: $*" >&2
	exit 1
}

while [ $# -gt 0 ]; do
	case "$1" in
	--sums)
		[ $# -ge 2 ] || fail "--sums needs a value. Copy the whole line from Mergepace's Agents screen."
		sums=$2
		shift 2
		;;
	--code)
		[ $# -ge 2 ] || fail "--code needs a value. Copy the whole line from Mergepace's Agents screen."
		code=$2
		shift 2
		;;
	--service)
		service=' --service'
		shift
		;;
	*)
		fail "unknown option $1. Copy the whole line from Mergepace's Agents screen."
		;;
	esac
done

case "$sums" in
'' | *[!0-9a-f]*) fail "--sums must be the 64-letter hash from Mergepace's Agents screen. Copy the whole line from there." ;;
esac
[ ${#sums} -eq 64 ] || fail "--sums must be the 64-letter hash from Mergepace's Agents screen. Copy the whole line from there."
case "$code" in
*[!A-Z-]*) fail "--code must look like BCDF-GHJK. Copy the whole line from Mergepace's Agents screen." ;;
esac

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "this script installs on Linux and macOS only. This is $(uname -s)." ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "there's no Mergepace build for $(uname -m) machines." ;;
esac
name="mergepace-$os-$arch"

if command -v sha256sum >/dev/null 2>&1; then
	sum256() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sum256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	fail "neither sha256sum nor shasum is installed, so the download can't be checked. Install one, then run the line again."
fi
command -v curl >/dev/null 2>&1 || fail "curl isn't installed. Install it, then run the line again."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' INT TERM

curl -fsSL "$server/download/SHA256SUMS" -o "$tmp/SHA256SUMS" || fail "couldn't download the list of builds from $server."
[ "$(sum256 "$tmp/SHA256SUMS")" = "$sums" ] || fail "the list of builds isn't the one Mergepace's screen showed you, so nothing was installed. Make a new line on the Agents screen and run it again."
want=$(awk -v f="$name" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
[ -n "$want" ] || fail "this server has no build for $os-$arch. Ask whoever runs it to add $name."

curl -fsSL "$server/download/$name" -o "$tmp/$name" || fail "couldn't download $name from $server."
[ "$(sum256 "$tmp/$name")" = "$want" ] || fail "the download of $name is damaged or changed, so nothing was installed. Run the line again."

bin="$HOME/.local/bin"
mkdir -p "$bin"
chmod 755 "$tmp/$name"
mv -f "$tmp/$name" "$bin/mergepace"
echo "Installed mergepace in $bin."
case ":$PATH:" in
*":$bin:"*) ;;
*) echo "Add $bin to your PATH to run mergepace by name." ;;
esac

if [ -n "$code" ]; then
	exec "$bin/mergepace" setup --server "$server" --code "$code"$service
fi
echo "Next: $bin/mergepace login --server $server"
`
