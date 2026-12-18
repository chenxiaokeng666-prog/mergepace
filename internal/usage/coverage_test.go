package usage

import (
	"testing"
	"time"
)

func TestCoverage(t *testing.T) {
	t.Parallel()
	var c Coverage
	c.Add(3, 1)
	c.Add(4, 2)
	if c.Runs() != 10 || c.Text() != "7 of 10 runs" || c.From() != "from 7 of 10 runs" {
		t.Fatalf("got %+v %q", c, c.Text())
	}
	if !c.Enough() {
		t.Fatal("70% should be enough")
	}
	c.Add(0, 1)
	if c.Enough() {
		t.Fatal("7 of 11 is under 70%")
	}
	if got := (Coverage{Ran: 1}).Text(); got != "1 of 1 run" {
		t.Fatalf("got %q", got)
	}
}

func TestCoverageRange(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 18, 0, 0, 0, time.UTC)
	from, to := CoverageRange(now)
	if from.Format("2006-01-02") != "2026-11-15" || to.Format("2006-01-02") != "2026-11-21" {
		t.Fatalf("got %v to %v", from, to)
	}
}
