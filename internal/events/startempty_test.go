package events

import (
	"slices"
	"testing"
)

// A start_empty Detail carries the start's rule and the reason, only as
// plain codes, and the older readers still read the rest.
func TestStartEmptyDetailFor(t *testing.T) {
	t.Parallel()
	d := StartEmptyDetailFor("light", "files", []StartEmptySkip{{Task: 4, Kind: "files", Holder: "pr7"}}, "new_work", "no_free_task")
	if d != "light files 4:files:pr7 rule=new_work why=no_free_task" {
		t.Fatalf("detail %q", d)
	}
	tier, kinds, skips := ParseStartEmpty(d)
	if tier != "light" || !slices.Equal(kinds, []string{"files"}) || len(skips) != 1 || skips[0].Task != 4 {
		t.Fatalf("parsed %q %v %v", tier, kinds, skips)
	}
	if r, w := StartEmptyRuleWhy(d); r != "new_work" || w != "no_free_task" {
		t.Fatalf("rule %q why %q", r, w)
	}
	// No skipped tasks: the rule isn't read as one.
	d = StartEmptyDetailFor("-", "-", nil, "merge", "pace_reached")
	if d != "- - - rule=merge why=pace_reached" {
		t.Fatalf("detail %q", d)
	}
	if _, kinds, skips := ParseStartEmpty(d); len(kinds) != 0 || len(skips) != 0 {
		t.Fatalf("parsed kinds %v skips %v", kinds, skips)
	}
	// Text that isn't a plain code is left out; old events have neither.
	d = StartEmptyDetailFor("-", "-", nil, "new work <b>", "")
	if r, w := StartEmptyRuleWhy(d); r != "" || w != "" || d != "- - -" {
		t.Fatalf("detail %q rule %q why %q", d, r, w)
	}
	if r, w := StartEmptyRuleWhy("light files 4:files:pr7"); r != "" || w != "" {
		t.Fatalf("old event: %q %q", r, w)
	}
}
