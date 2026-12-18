package web

import (
	"strings"
	"testing"
)

// The note sent to the planner must match the rule that starts a given-back
// task's count over: only its Paths line (taskMark, #5339, #6490).
func TestGivenBackNoteMatchesResetRule(t *testing.T) {
	t.Parallel()
	for _, want := range []string{"only a changed Paths line hands it out again", "Hand it out again"} {
		if !strings.Contains(givenBackNote, want) {
			t.Errorf("givenBackNote lacks %q: %s", want, givenBackNote)
		}
	}
	if strings.Contains(givenBackNote, "an edit hands it out again") {
		t.Errorf("givenBackNote says any edit hands a task out again: %s", givenBackNote)
	}
}
