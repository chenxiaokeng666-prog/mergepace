package route

import (
	"regexp"
	"strconv"
	"strings"
)

// MaxCausedBy is the most "Caused by" numbers read from one issue.
const MaxCausedBy = 5

// causedByLine is a "Caused by: #41" line (any case, the colon optional),
// alone on its line, with an optional list marker or bold. The refs follow.
var causedByLine = regexp.MustCompile(`(?i)^\s*(?:[-*+]\s*)?(?:\*\*)?caused\s+by(?:\*\*)?\s*:?\s*(?:\*\*)?\s*(.*)$`)

// ParseCausedBy reads the issue numbers a bug points back to from its text:
// lines like "Caused by: #41" or "caused by #41, #42" (the same way
// ParseAfter reads "After:"). Only the numbers are returned, never the
// text, without repeats, in order, at most MaxCausedBy.
func ParseCausedBy(body string) []int {
	var out []int
	seen := map[int]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		m := causedByLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for _, w := range strings.FieldsFunc(m[1], func(c rune) bool { return c == ',' || c == ' ' || c == '\t' }) {
			if lw := strings.ToLower(w); lw == "and" || lw == "&" {
				continue
			}
			w = strings.TrimRight(strings.Trim(w, "`*"), ".;:")
			if !taskRef.MatchString(w) {
				break
			}
			n, err := strconv.Atoi(w[1:])
			if err != nil {
				break
			}
			if !seen[n] && len(out) < MaxCausedBy {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}
