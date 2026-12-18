package web

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// #6137: a pull request with requested changes that changes a file agents
// never edit carries that file in ChangeRequest.PersonFiles, so the
// dispatcher holds it for a person instead of starting a builder.
func TestDispatchChangeRequestPersonFiles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files string
		want  []string
	}{
		{"agent rules file", `[{"filename":"docs/a.md"},{"filename":"AGENTS.md"}]`, []string{"AGENTS.md"}},
		{"config file", `[{"filename":".mergepace.yml"}]`, []string{".mergepace.yml"}},
		{"ordinary files", `[{"filename":"docs/a.md"}]`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDispatchHost(t)
			h.set(func() {
				h.pulls = []string{agentPull(1, "h1", -time.Hour)}
				h.files = map[int]string{1: tc.files}
				h.reviews[1] = `[{"state":"CHANGES_REQUESTED","commit_id":"h1","user":{"login":"rev1"},"submitted_at":"` + dts(-30*time.Minute) + `"}]`
				h.bodies[1] = "Closes #12"
				h.perms = map[string]string{"rev1": "write"}
			})
			f := h.facts(t)
			if len(f.ChangesRequested) != 1 {
				t.Fatalf("changes requested %+v, want #1", f.ChangesRequested)
			}
			if got := f.ChangesRequested[0].PersonFiles; !slices.Equal(got, tc.want) {
				t.Fatalf("PersonFiles %q, want %q (files %s)", got, tc.want, strings.TrimSpace(tc.files))
			}
		})
	}
}
