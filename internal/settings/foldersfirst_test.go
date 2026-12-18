package settings

import (
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

func TestFoldersFirstLooser(t *testing.T) {
	t.Parallel()
	off := false
	on, none := config.Default(), config.Default()
	none.Routing.FoldersFirst = &off
	if got := FoldersFirstLooser(on, none); len(got) != 1 {
		t.Errorf("on to off: %v, want one Looser line", got)
	}
	cases := []struct {
		name     string
		from, to config.Config
	}{{"off to on", none, on}, {"no change", on, on}, {"off to off", none, none}}
	for _, tc := range cases {
		if got := FoldersFirstLooser(tc.from, tc.to); got != nil {
			t.Errorf("%s: %v, want none", tc.name, got)
		}
	}
}

// A repository's own choice replaces the server's; none keeps it.
func TestFoldersFirstApply(t *testing.T) {
	t.Parallel()
	base := config.Default()
	if !(Settings{}).Apply(base).FoldersFirstOn() {
		t.Error("not set: want on")
	}
	off, on := false, true
	if (Settings{FoldersFirst: &off}).Apply(base).FoldersFirstOn() {
		t.Error("saved off: want off")
	}
	base.Routing.FoldersFirst = &off
	if !(Settings{FoldersFirst: &on}).Apply(base).FoldersFirstOn() {
		t.Error("server off, repository on: want on")
	}
	if (Settings{}).Apply(base).FoldersFirstOn() {
		t.Error("server off, none saved: want off")
	}
}
