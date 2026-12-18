package dispatch

import (
	"strings"
	"testing"
	"time"
)

// #6137: requested changes on a pull request that changes files agents
// never edit start no builder, and the hold says a person pushes.
func TestChangesInPersonFilesStartNoBuilder(t *testing.T) {
	t.Parallel()
	runDecideCases(t, []decideCase{
		{
			name: "person-only files hold the fix",
			edit: func(f *Facts) {
				f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: ago(time.Hour), Task: "#3", PersonFiles: []string{"ci/pipeline.yml"}}}
			},
			want: want{held: []string{"agents never edit these files"}},
		},
		{
			name: "no such files still start a builder",
			edit: func(f *Facts) {
				f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: ago(time.Hour), Task: "#3"}}
			},
			want: want{rules: []Rule{RuleChanges}},
		},
	})
}

func TestPersonPushesWhy(t *testing.T) {
	t.Parallel()
	one := PersonPushesWhy(9, []string{"ci/pipeline.yml"})
	if !strings.Contains(one, "#9") || !strings.Contains(one, "ci/pipeline.yml") || !strings.Contains(one, "a file agents never edit") {
		t.Errorf("one file: %q", one)
	}
	many := PersonPushesWhy(9, []string{"a", "b", "c", "d", "e"})
	if !strings.Contains(many, "a, b, c and 2 more") {
		t.Errorf("many files: %q", many)
	}
}
