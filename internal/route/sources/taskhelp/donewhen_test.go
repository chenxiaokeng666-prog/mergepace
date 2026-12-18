package taskhelp

import (
	"strings"
	"testing"
)

func TestDoneWhen(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"":                                       "",
		"No such part.":                          "",
		"Done when: it works":                    "it works",
		"**Done when:** it works\n\nPaths: a.go": "it works",
		"## Problem\nx\n## Done when\n- a\n- b\n## Notes\nz": "- a\n- b",
		"Done when\r\n- a\r\n- b":                            "- a\n- b",
		"Done when: a\u202eb":                                "",
	}
	for in, want := range cases {
		if got := DoneWhen(in, 100); got != want {
			t.Errorf("DoneWhen(%q) = %q, want %q", in, got, want)
		}
	}
	if got := DoneWhen("Done when: "+strings.Repeat("x", 105), 100); len([]rune(got)) != 100 {
		t.Errorf("a long text is cut to 100 characters, got %d", len([]rune(got)))
	}
}
