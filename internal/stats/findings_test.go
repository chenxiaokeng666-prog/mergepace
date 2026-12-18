package stats

import "testing"

// Rule 19 (#868): shown for the file pattern in the most pull requests
// once one is in 3 or more, never below that; its numbers count pull
// requests (#2783).
func TestSuggestRepeatedFindings(t *testing.T) {
	t.Parallel()
	none(t, SuggestInput{RepeatedFindings: []RepeatedFinding{{Pattern: "internal/web/*.go", Reviews: 2}}})
	none(t, SuggestInput{RepeatedFindings: []RepeatedFinding{{Pattern: "", Reviews: 9}}})

	s := only(t, SuggestInput{RepeatedFindings: []RepeatedFinding{
		{Pattern: "docs/*.md", Reviews: 3},
		{Pattern: "internal/web/*.go", Reviews: 4},
		{Pattern: "cmd/*.go", Reviews: 2},
	}}, SuggestRepeatedFindings)
	if s.Sentence != "Reviewers asked for the same fix 4 times: add a line to AGENTS.md (or Rules for agents)." {
		t.Errorf("sentence %q", s.Sentence)
	}
	if s.Kind != KindAsk || s.Action() != ActionOpen || s.Anchor != AnchorInstructions || s.Count != 4 {
		t.Errorf("suggestion %+v", s)
	}
	if s.Why != "Shown when reviews asked for changes on files of one kind in one folder (for example internal/web/*.go) in 3 or more pull requests in 14 days." {
		t.Errorf("why %q", s.Why)
	}
	want := []Number{{"Files", "internal/web/*.go"}, {"Pull requests where reviewers asked for it", "4"}, {"Other files asked for in 3 or more pull requests", "1"}}
	if len(s.Numbers) != len(want) {
		t.Fatalf("numbers %+v", s.Numbers)
	}
	for i := range want {
		if s.Numbers[i] != want[i] {
			t.Errorf("number %d = %+v, want %+v", i, s.Numbers[i], want[i])
		}
	}
}
