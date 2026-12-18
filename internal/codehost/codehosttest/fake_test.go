package codehosttest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

func newFake(t *testing.T) Fixture {
	f := NewFake("dev")
	f.AddRepo("r1", "acme/app")
	f.AddChange("r1", 1, "abc123", codehost.Files{Paths: []string{"a.go"}})
	f.AddChange("r1", 2, "def456", codehost.Files{TooMany: true})
	return Fixture{
		Host: f, RepoPath: "acme/app", Change: 1, Head: "abc123", Member: "dev", Stranger: "eve",
		Missing: "acme/none", Many: 2, Rename: func(p string) { f.Rename("r1", p) },
	}
}

func TestFakePassesTheKit(t *testing.T) { t.Parallel(); Run(t, newFake) }

func TestFakeMergesTheExactCommit(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	h := f.Host
	ctx := context.Background()
	if err := h.Merge(ctx, "r1", 1, "abc123"); err != nil {
		t.Fatal(err)
	}
	if ch, _ := h.OpenChanges(ctx, "r1"); len(ch) != 1 || ch[0].Number != 2 {
		t.Errorf("after the merge the open changes are %+v, want only #2", ch)
	}
	if h.Caps().Has(codehost.CapEvents) || h.Caps().Has(codehost.CapApprovals) || h.Caps().Has(codehost.CapCheck) {
		t.Errorf("the made-up host has no events, approvals or check: %v", h.Caps())
	}
}

func TestFakeReadsWindows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := NewFake()
	f.AddRepo("r1", "acme/app")
	day := func(d int) time.Time { return time.Date(2026, 3, d, 0, 0, 0, 0, time.UTC) }
	f.AddMerged("r1", 1, day(1), day(3))          // closed before the window
	f.AddMerged("r1", 2, day(4), day(7))          // open during it
	f.AddMerged("r1", 3, day(12), day(13))        // created after it
	f.AddChange("r1", 4, "abc", codehost.Files{}) // open, created in 2026-01
	f.AddRun("r1", codehost.Run{ID: "1", Branch: "main", Created: day(5), Result: codehost.RunFailed, Failure: codehost.FailureTimedOut})
	f.AddRun("r1", codehost.Run{ID: "2", Branch: "dev", Created: day(6)})
	f.AddRun("r1", codehost.Run{ID: "3", Branch: "main", Created: day(10)}) // at the end: not in [from, to)

	var w codehost.Windowed = f
	cs, err := w.ChangesBetween(ctx, "r1", day(5), day(10))
	if err != nil || len(cs) != 2 || cs[0].Number != 2 || cs[1].Number != 4 {
		t.Errorf("ChangesBetween = %+v, %v; want #2 and #4", cs, err)
	}
	rs, _ := w.RunsBetween(ctx, "r1", "", day(5), day(10))
	if len(rs) != 2 || rs[0].Failure != codehost.FailureTimedOut {
		t.Errorf("RunsBetween(all) = %+v", rs)
	}
	if rs, _ := w.RunsBetween(ctx, "r1", "dev", day(5), day(10)); len(rs) != 1 || rs[0].ID != "2" {
		t.Errorf("RunsBetween(dev) = %+v", rs)
	}
	if _, err := w.RunsBetween(ctx, "nope", "", day(5), day(10)); err == nil {
		t.Error("an unknown repository must be an error")
	}
}

func TestFakeKeepsOneCheckPerCommit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := NewFake()
	f.AddRepo("r1", "acme/app")
	var r codehost.CheckReporter = f
	if err := r.ReportCheck(ctx, "r1", "abc", codehost.Check{State: codehost.CheckPending, Title: "waiting"}); err != nil {
		t.Fatal(err)
	}
	if err := r.ReportCheck(ctx, "r1", "abc", codehost.Check{State: codehost.CheckPass, Title: "ok"}); err != nil {
		t.Fatal(err)
	}
	if c, ok := f.Checks("r1", "abc"); !ok || c.State != codehost.CheckPass || c.Title != "ok" {
		t.Errorf("Checks = %+v, %v; want the second report only", c, ok)
	}
	if _, ok := f.Checks("r1", "other"); ok {
		t.Error("a commit nobody reported on has no check")
	}
	if err := r.ReportCheck(ctx, "r1", "abc", codehost.Check{State: "bogus"}); err != nil {
		t.Fatal(err)
	}
	if c, _ := f.Checks("r1", "abc"); c.State != codehost.CheckFail {
		t.Errorf("unknown state kept as %q, want fail", c.State)
	}
}

func TestFakeCheckOnUnknownRepoIsNotFound(t *testing.T) {
	t.Parallel()
	f := NewFake()
	err := f.ReportCheck(context.Background(), "nope", "abc", codehost.Check{State: codehost.CheckPass})
	if !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if _, ok := f.Checks("nope", "abc"); ok {
		t.Error("an unknown repository has no checks")
	}
}
