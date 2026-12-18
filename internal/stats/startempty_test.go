package stats

import (
	"testing"

	"github.com/mergepace/mergepace/internal/events"
)

// A merge-rule start that found nothing is counted apart from a new_work
// one, old events count as unknown, and the top reason is of new_work.
func TestEmptyStartsOf(t *testing.T) {
	t.Parallel()
	g := func(detail string, n int) PreventedGroup {
		return PreventedGroup{Kind: events.StartEmpty, Detail: detail, Events: n}
	}
	got := EmptyStartsOf([]PreventedGroup{
		g("light - - rule=new_work why=no_free_task", 3),
		g("light - - rule=new_work why=pace_reached", 1),
		g("light files 4:files:pr7 rule=merge why=no_free_task", 5),
		g("light files", 2),
		{Kind: events.TaskAsked, Detail: "x", Events: 9},
	})
	want := EmptyStarts{Total: 11, NewWork: 4, Other: 5, Unknown: 2, TopWhy: "no_free_task", TopWhyCount: 3}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := EmptyStartsOf(nil); got != (EmptyStarts{}) {
		t.Fatalf("empty: %+v", got)
	}
}

// Empty starts group by rule, then reason; events with no rule are left out.
func TestEmptyStartsByReason(t *testing.T) {
	t.Parallel()
	g := func(detail string, n int) PreventedGroup {
		return PreventedGroup{Kind: events.StartEmpty, Detail: detail, Events: n}
	}
	got := EmptyStartsByReason([]PreventedGroup{
		g("light - - rule=new_work why=open_limit", 3),
		g("light - - rule=new_work why=open_limit", 2),
		g("light - - rule=new_work", 1),
		g("light files 4:files:pr7 rule=merge why=no_free_task", 5),
		g("light files", 2),
		{Kind: events.TaskAsked, Detail: "rule=merge", Events: 9},
	})
	if got["new_work"]["open_limit"] != 5 || got["new_work"][""] != 1 || got["merge"]["no_free_task"] != 5 || len(got) != 2 {
		t.Fatalf("got %v", got)
	}
	if got := EmptyStartsByReason(nil); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
}
