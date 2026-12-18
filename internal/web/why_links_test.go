package web

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/notify"
	"github.com/mergepace/mergepace/internal/stuck"
)

// #5158: Today's rows and the notifications link to the why page, and a
// merge Mergepace made offers "Undo this merge".

func hasAction(as []*uiAction, label, href string) bool {
	for _, a := range as {
		if a != nil && a.Label == label && a.Href == href {
			return true
		}
	}
	return false
}

func TestNeedsYouRowsLinkToWhy(t *testing.T) {
	t.Parallel()
	d := liveData{Repo: "acme/app", Stuck: []stuckLine{
		{Item: stuck.Item{Kind: stuck.CIStopped, Ref: "PR #7"}},
		{Item: stuck.Item{Kind: stuck.Held, Ref: "#40"}, SetAside: "#40"},
	}}
	pr := d.stuckRow(0, d.Stuck[0])
	if !hasAction(pr.Also, "Why", "/r/acme/app/pr/7") {
		t.Fatalf("pull request row: no Why link: %+v", pr.Also)
	}
	task := d.stuckRow(1, d.Stuck[1])
	if !hasAction(task.Also, "Why", whyTaskPath("acme/app", "#40")) {
		t.Fatalf("task row: no Why link: %+v", task.Also)
	}
}

func TestNotificationsLinkToWhyAndUndo(t *testing.T) {
	t.Parallel()
	app, err := New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	for pr, by := range map[int]string{7: events.MergedByMergepace(), 8: "someone"} {
		app.Events.Add(events.Event{At: at, Repo: "acme/app", Kind: events.MergeRecorded, PR: pr,
			Detail: events.MergeDetail(events.Merge{Head: "abc1234", By: by, ApprovalsKnown: true, Rule: "Docs"})})
	}
	items := []notify.Item{
		{Repo: "acme/app", PR: 7, Kind: notify.KindMerged, Text: "#7 was merged."},
		{Repo: "acme/app", PR: 8, Kind: notify.KindMerged, Text: "#8 was merged."},
		{Repo: "acme/app", PR: 9, Kind: notify.KindCIRed, Text: "Tests failed on #9."},
		{Repo: "acme/app", Kind: notify.KindMainRed, Text: "Tests are failing on main."},
	}
	rows := noteRows(items, nil, at)
	app.noteWhyLinks(rows)
	ui := noteUIRows(rows)
	if !hasAction(ui[0].Also, "Why", "/r/acme/app/pr/7") || !hasAction(ui[0].Also, "Undo this merge", "/r/acme/app/undo/7") {
		t.Fatalf("Mergepace's merge: %+v", ui[0].Also)
	}
	if !hasAction(ui[1].Also, "Why", "/r/acme/app/pr/8") || hasAction(ui[1].Also, "Undo this merge", "/r/acme/app/undo/8") {
		t.Fatalf("a person's merge must link to why but not offer undo: %+v", ui[1].Also)
	}
	if !hasAction(ui[2].Also, "Why", "/r/acme/app/pr/9") {
		t.Fatalf("tests failed: %+v", ui[2].Also)
	}
	if len(ui[3].Also) != 0 {
		t.Fatalf("an alert about the repository has no why page: %+v", ui[3].Also)
	}
}
