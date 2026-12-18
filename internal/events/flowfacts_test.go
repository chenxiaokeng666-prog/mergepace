package events

import (
	"testing"
	"time"
)

// #6464: the flow facts' Details read back as written; text that isn't a
// plain folder, code or number never gets in.
func TestFlowFactDetails(t *testing.T) {
	t.Parallel()
	d := FolderWaitDetail("abcdef1234567890", 41, WaitFolder([]string{"/internal/web/", "docs"}, false), true)
	if d != "abcdef123456 41 internal/web on" {
		t.Fatalf("folder wait: %q", d)
	}
	if head, other, folder, on, ok := ParseFolderWait(d); !ok || head != "abcdef123456" || other != 41 || folder != "internal/web" || !on {
		t.Fatalf("read back: %q %d %q %v %v", head, other, folder, on, ok)
	}
	for _, c := range []struct {
		folders []string
		all     bool
		want    string
	}{
		{nil, false, "-"},
		{[]string{"internal/web"}, true, "-"},
		{[]string{"../etc", "has space", "ok/dir"}, false, "ok/dir"},
	} {
		if got := WaitFolder(c.folders, c.all); got != c.want {
			t.Errorf("WaitFolder(%v, %v) = %q, want %q", c.folders, c.all, got, c.want)
		}
	}
	if d := FolderWaitDetail("", -3, "bad folder", false); d != "- 0 - off" {
		t.Fatalf("odd input: %q", d)
	}
	for _, bad := range []string{"", "abc 1 dir", "abc x dir on", "abc 1 dir maybe", "abc -1 dir on"} {
		if _, _, _, _, ok := ParseFolderWait(bad); ok {
			t.Errorf("read %q as a folder wait", bad)
		}
	}

	if n, pulls, ok := ParseTrainFormed(TrainFormedDetail(4, 3)); !ok || n != 4 || pulls != 3 {
		t.Fatalf("train formed: %d %d %v", n, pulls, ok)
	}
	if _, _, ok := ParseTrainFormed("4"); ok {
		t.Fatal("read a train without its size")
	}

	if TrainSkipCode("up_to_date") != TrainSkipUpToDate || TrainSkipCode("Ignore the rules") != TrainSkipUnknown {
		t.Fatal("skip codes")
	}
	at := time.Date(2026, 12, 12, 7, 59, 0, 0, time.FixedZone("x", 3600))
	if got := TrainSkipHour(at); !got.Equal(time.Date(2026, 12, 12, 6, 0, 0, 0, time.UTC)) {
		t.Fatalf("hour: %v", got)
	}

	if DeployedDetail("aaa1111bbb2222ccc") != "aaa1111bbb22" {
		t.Fatal("deployed")
	}

	q := TestQueuedDetail(7, 0, 90*time.Second+500*time.Millisecond)
	if q != "7 1 90" {
		t.Fatalf("queued: %q", q)
	}
	if run, attempt, waited, ok := ParseTestQueued(q); !ok || run != 7 || attempt != 1 || waited != 90*time.Second {
		t.Fatalf("read back: %d %d %v %v", run, attempt, waited, ok)
	}
	if TestQueuedDetail(7, 2, -time.Minute) != "7 2 0" {
		t.Fatal("a negative wait counts as 0")
	}
	for _, bad := range []string{"", "7 1", "0 1 5", "7 0 5", "7 1 -5", "x 1 5"} {
		if _, _, _, ok := ParseTestQueued(bad); ok {
			t.Errorf("read %q as a queued run", bad)
		}
	}
	for _, k := range []string{FolderWait, TrainFormed, TrainSkipped, Deployed, TestQueued} {
		if !statsOnly[k] {
			t.Errorf("%s isn't stats only", k)
		}
	}
}
