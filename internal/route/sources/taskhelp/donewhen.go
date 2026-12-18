package taskhelp

import (
	"regexp"
	"strings"
)

var doneHead = regexp.MustCompile(`(?i)^\s*(?:#{1,6}\s*)?(?:\*\*|__)?\s*done when\s*:?\s*(?:\*\*|__)?\s*:?\s*(.*)$`)

// DoneWhen is the "Done when" part of a description: the text of a line
// that starts "Done when" (as a heading or after "**"), up to the next
// heading or "Paths:" line. "" when there is none or it isn't plain text. It keeps at most max
// characters.
func DoneWhen(desc string, max int) string {
	var got []string
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(desc, "\r\n", "\n"), "\n") {
		if m := doneHead.FindStringSubmatch(line); m != nil && !in {
			in = true
			if s := strings.TrimSpace(m[1]); s != "" {
				got = append(got, s)
			}
			continue
		}
		if in {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "#") || strings.HasPrefix(strings.ToLower(l), "paths:") {
				break
			}
			got = append(got, strings.TrimRight(line, " \t"))
		}
	}
	s := strings.TrimSpace(strings.Join(got, "\n"))
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r != '\n' && r != '\t' && !PlainText(string(r)) }) {
		return ""
	}
	return s
}
