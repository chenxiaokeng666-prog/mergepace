package route

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/taskcheck"
)

// checkTask is what taskcheck reads for t.
func checkTask(t Task) taskcheck.Task {
	c := taskcheck.Task{Body: t.checkText, Paths: slices.Clone(t.Paths)}
	for _, a := range t.after {
		if n, err := strconv.Atoi(strings.TrimPrefix(a, "#")); err == nil {
			c.After = append(c.After, n)
		}
	}
	return c
}

// cutCheckText is body cut to MaxCheckText at a character boundary, for
// Task.checkText.
func cutCheckText(body string) string {
	if len(body) <= MaxCheckText {
		return body
	}
	body = body[:MaxCheckText]
	for len(body) > 0 && !utf8.ValidString(body) {
		body = body[:len(body)-1]
	}
	return body
}
