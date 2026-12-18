package config

import (
	"strings"
	"testing"
)

func TestRepoStartEvent(t *testing.T) {
	for in, want := range map[string]bool{
		"launch:\n  start_event: true\n":   true,
		"launch: {start_event: True}":      true,
		"launch:\n  start_event: false\n":  false,
		"launch:\n  start_event: yes\n":    false,
		"launch:\n  start_event: \"true\"": false,
		"launch: [x":                       false,
		"":                                 false,
		"tasks: {create_label: true}":      false,
		strings.Repeat("#", 70<<10):        false,
	} {
		if got := RepoStartEvent([]byte(in)); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}
