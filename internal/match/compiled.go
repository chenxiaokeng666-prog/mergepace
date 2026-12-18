package match

import (
	"path"
	"strings"
)

// Matcher is one pattern read once, to match many paths: Match(p) is
// Glob(pattern, p), without reading the pattern again and, for patterns of
// up to maxFast segments, without allocating.
type Matcher struct {
	pattern string
	segs    []seg
}

// seg is one segment of a pattern.
type seg struct {
	text    string
	any     bool // "**": zero or more segments
	literal bool // no wildcard: matched with ==
}

// maxFast is the most pattern segments (after "**" runs are collapsed) the
// allocation-free matcher handles; longer patterns go through glob.
const maxFast = 63

// Compile reads pattern once for matching many paths.
func Compile(pattern string) Matcher {
	pat := collapse(strings.Split(pattern, "/"))
	m := Matcher{pattern: pattern, segs: make([]seg, len(pat))}
	for i, s := range pat {
		m.segs[i] = seg{text: s, any: s == "**", literal: !strings.ContainsAny(s, `*?[]\`)}
	}
	return m
}

// Pattern is the pattern m was compiled from.
func (m Matcher) Pattern() string { return m.pattern }

// Match reports whether p matches m's pattern, as Glob does.
func (m Matcher) Match(p string) bool {
	n := len(m.segs)
	if n > maxFast {
		return glob(m.pattern, p, false)
	}
	// active has bit i set when pattern segments [0, i) matched the path
	// segments read so far. Each path segment moves every active state at
	// most one step: time is (pattern segments × path segments), like glob.
	active := m.closure(1)
	for start := 0; ; {
		end := strings.IndexByte(p[start:], '/')
		last := end < 0
		var s string
		if last {
			s = p[start:]
		} else {
			s = p[start : start+end]
		}
		var next uint64
		for i := 0; i < n && active>>i != 0; i++ {
			if active&(1<<i) == 0 {
				continue
			}
			sg := &m.segs[i]
			switch {
			case sg.any:
				next |= 1 << i // "**" takes this segment and stays
			case sg.literal:
				if sg.text == s {
					next |= 1 << (i + 1)
				}
			default:
				if ok, err := path.Match(sg.text, s); err == nil && ok {
					next |= 1 << (i + 1)
				}
			}
		}
		active = m.closure(next)
		if active == 0 || last {
			break
		}
		start += end + 1
	}
	return active&(1<<n) != 0
}

// closure adds to active every state reached by "**" matching zero
// segments.
func (m Matcher) closure(active uint64) uint64 {
	for i := range m.segs {
		if m.segs[i].any && active&(1<<i) != 0 {
			active |= 1 << (i + 1)
		}
	}
	return active
}

// Set is many patterns read once.
type Set []Matcher

// CompileSet compiles each of patterns.
func CompileSet(patterns []string) Set {
	s := make(Set, len(patterns))
	for i, p := range patterns {
		s[i] = Compile(p)
	}
	return s
}

// Any reports whether p matches at least one pattern of s, as Any does.
func (s Set) Any(p string) bool {
	for i := range s {
		if s[i].Match(p) {
			return true
		}
	}
	return false
}
