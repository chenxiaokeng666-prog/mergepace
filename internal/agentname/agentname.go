// Package agentname compares agent names by identity. A run Mergepace
// starts ends its agent name with its start ID ("builder-a-s-7f3c"), so the
// same agent role gets a new name every run; its stable name leaves that
// start ID out ("builder-a").
package agentname

import (
	"strings"

	"github.com/mergepace/mergepace/internal/launcher"
)

// Stable is an agent's identity: its name trimmed and in lower case, without
// a trailing start ID (the format launcher.StartIDFromAgent reads: "-s-" and
// 4 to 32 hex characters, with something before it). "octo/builder-a-s-7f3c"
// and "Octo/Builder-A" are both "octo/builder-a". Only one start ID is taken
// off. Names that only look like one stay whole: "builder-s-a" (too short),
// "builder-s-xyz1" (not hex), "-s-7f3c" (nothing before it).
func Stable(name string) string {
	return strings.ToLower(Base(name))
}

// Base is Stable with the name's case kept: trimmed, without a trailing
// start ID. A database that lowers names its own way (PostgreSQL's lower()
// changes ASCII letters only under a C or POSIX character type) gets Base
// and lowers it the same way as the names it stores, so identical names
// always match. "Octo/Éric-A-s-7F3C" is "Octo/Éric-A".
func Base(name string) string {
	name = strings.TrimSpace(name)
	if base, _, ok := launcher.StartIDFromAgent(name); ok {
		return strings.TrimSpace(base)
	}
	return name
}

// Same reports whether two agent names are the same agent: equal under
// Unicode case folding (strings.EqualFold) once trimmed, as Mergepace has
// always compared them, or equal the same way once each start ID is left
// out (Base). Folding matches pairs lowering alone doesn't ("ſ" and "s",
// "σ" and "ς", "µ" and "μ"), so this is stricter than both, never looser:
// any pair that matched before still does. It isn't transitive across folded
// pairs: "b-a-ſ-1111" matches "b-a-s-1111" (folding), which matches "b-a"
// (start ID left out), but "b-a-ſ-1111" doesn't match "b-a" (its "ſ" isn't
// an ASCII "s", so no start ID is left out). That is harmless: nothing
// groups names by chaining Same, each pair is asked on its own, and the
// folded form only ever matched the exact name before. Two runs of one role are the
// same agent here; count working agents by full name instead.
func Same(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) ||
		strings.EqualFold(Base(a), Base(b))
}

// StartIDSuffix is what follows a stable name in the name of a run
// Mergepace started, before the start ID's hex.
const StartIDSuffix = "-s-"

// StartIDHexPattern matches the hex part of a start ID that Stable takes
// off, after StartIDSuffix, in a name already in lower case. It is fixed
// text, never built from a name, so a database can match every name of one
// stable name: the stable name itself, or the stable name, StartIDSuffix
// and text matching this pattern.
const StartIDHexPattern = `^[0-9a-f]{4,32}$`

// LauncherMark joins a stable name and the launcher its runs come from
// (OfLauncher): "reviewer@l-1a2b".
const LauncherMark = "@"

// OfLauncher is name as the run of launcher launcherID it comes from: its
// stable name with LauncherMark and the launcher's ID, the start ID kept at
// the end, so runs of two launchers that took one name are two agents
// (Same is false), and runs of one launcher stay one (#2879).
// "reviewer-s-7f3c" of launcher l-2 is "reviewer@l-2-s-7f3c", and
// "octo/reviewer" is "octo/reviewer@l-2". A name already of that launcher
// (any case) is kept as it is, and so is any name when launcherID is empty
// or has spaces.
func OfLauncher(name, launcherID string) string {
	name, launcherID = strings.TrimSpace(name), strings.TrimSpace(launcherID)
	if name == "" || launcherID == "" || strings.ContainsAny(launcherID, " \t\r\n") {
		return name
	}
	base, start := name, ""
	if b, id, ok := launcher.StartIDFromAgent(name); ok {
		base, start = b, "-"+id
	}
	if !strings.HasSuffix(strings.ToLower(base), strings.ToLower(LauncherMark+launcherID)) {
		base += LauncherMark + launcherID
	}
	return base + start
}

// Plain is name without the launcher OfLauncher put in it: the text from
// the last LauncherMark up to the start ID (or the end) left out, when it
// names no folder ("/"). "octo/reviewer@l-2-s-7f3c" is
// "octo/reviewer-s-7f3c". Names compared by their Plain forms match more
// often, never less (every pair Same matches still does), so it only ever
// makes an agent's names count as one.
func Plain(name string) string {
	name = strings.TrimSpace(name)
	base, start := name, ""
	if b, id, ok := launcher.StartIDFromAgent(name); ok {
		base, start = b, "-"+id
	}
	i := strings.LastIndex(base, LauncherMark)
	if i <= 0 || i == len(base)-1 || strings.Contains(base[i:], "/") {
		return name
	}
	return base[:i] + start
}
