package setupcheck

import (
	"strings"
	"testing"
)

// queueFacts is a repository whose merge.queue names the one queue the
// server has, with ci and check as what runs on the queue's events.
func queueFacts(ci, check Check) MergeQueue {
	return MergeQueue{Host: "GitHub", Queue: "github_merge_queue", Title: "GitHub merge queue",
		Names: []string{"github_merge_queue"}, Event: "merge_group", Example: "on: [pull_request, merge_group]", CI: ci, OwnCheck: check, CheckName: "Mergepace"}
}

func TestMergeQueueRow(t *testing.T) {
	t.Parallel()
	unknownName := queueFacts(Yes, Yes)
	unknownName.Queue, unknownName.Title = "gitlab_train", ""
	for _, c := range []struct {
		name    string
		f       MergeQueue
		state   State
		problem string
		says    []string
	}{
		{"both run on the queue", queueFacts(Yes, Yes), Done, "", []string{"Pull requests merge through GitHub merge queue", "merge_group"}},
		{"CI doesn't", queueFacts(No, Yes), Problem, ProblemMergeQueueMissing, []string{"on: [pull_request, merge_group]", "merges each pull request itself"}},
		{"the check doesn't", queueFacts(Yes, No), Problem, ProblemMergeQueueMissing, []string{"receive merge_group events on GitHub", `"Mergepace"`}},
		{"neither", queueFacts(No, No), Problem, ProblemMergeQueueMissing, []string{"Add merge_group", "receive merge_group events"}},
		// Not known yet: never shown as done.
		{"CI not read", queueFacts(NotRead, Yes), Unknown, "", []string{"couldn't check"}},
		{"check not read", queueFacts(Yes, NotRead), Unknown, "", []string{"couldn't check"}},
		// A name the server has no queue for counts as off, and says so.
		{"unknown name", unknownName, Problem, ProblemMergeQueueUnknown, []string{`"gitlab_train"`, `"github_merge_queue"`, "or to off"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r, ok := MergeQueueRow(c.f)
			if !ok || r.Key != KeyMergeQueue || r.State != c.state || r.Problem != c.problem {
				t.Fatalf("got %+v, %v", r, ok)
			}
			all := r.Title + " " + r.Detail
			for _, w := range c.says {
				if !strings.Contains(all, w) {
					t.Errorf("row %q doesn't say %q", all, w)
				}
			}
			if strings.Contains(all, "{") {
				t.Fatalf("placeholder left: %q", all)
			}
		})
	}
}

func TestMergeQueueRowOff(t *testing.T) {
	t.Parallel()
	for _, q := range []string{"", "off", "  "} {
		f := queueFacts(No, No)
		f.Queue = q
		if r, ok := MergeQueueRow(f); ok {
			t.Errorf("merge.queue %q: got a row %+v, want none while it's off", q, r)
		}
		if err := MergeQueueRefusal(f); err != nil {
			t.Errorf("turning merge.queue to %q refused: %v", q, err)
		}
	}
}

func TestMergeQueueRefusal(t *testing.T) {
	t.Parallel()
	if err := MergeQueueRefusal(queueFacts(Yes, Yes)); err != nil {
		t.Fatalf("both run on the queue, refused: %v", err)
	}
	unknownName := queueFacts(Yes, Yes)
	unknownName.Queue, unknownName.Title = "gitlab_train", ""
	for _, c := range []struct {
		name string
		f    MergeQueue
		says []string
		not  []string
	}{
		{"CI doesn't", queueFacts(No, Yes), []string{"can't be turned on yet", "Add merge_group to the events of the CI workflow"}, []string{"receive"}},
		{"the check doesn't", queueFacts(Yes, No), []string{"can't be turned on yet", "Let Mergepace's app receive merge_group events"}, []string{"CI workflow"}},
		{"neither", queueFacts(No, No), []string{"Add merge_group", "Let Mergepace's app receive merge_group"}, nil},
		// Not known yet is refused too (fail closed).
		{"not read", queueFacts(NotRead, NotRead), []string{"couldn't check yet", "Try again"}, nil},
		{"CI read, check not", queueFacts(Yes, NotRead), []string{"couldn't check yet"}, nil},
		{"unknown name", unknownName, []string{`"gitlab_train" isn't a merge queue`, `"github_merge_queue"`}, nil},
		{"no queues at all", MergeQueue{Queue: "github_merge_queue", CI: Yes, OwnCheck: Yes}, []string{"isn't a merge queue", "a merge queue this server has"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := MergeQueueRefusal(c.f)
			if err == nil {
				t.Fatal("turned on, want refused")
			}
			msg := err.Error()
			for _, w := range c.says {
				if !strings.Contains(msg, w) {
					t.Errorf("refusal %q doesn't say %q", msg, w)
				}
			}
			for _, w := range c.not {
				if strings.Contains(msg, w) {
					t.Errorf("refusal %q says %q, which isn't missing", msg, w)
				}
			}
			if strings.Contains(msg, "{") {
				t.Fatalf("placeholder left: %q", msg)
			}
		})
	}
}

// The CI step carries the adapter's example and none of its own: without
// one, no vendor syntax shows.
func TestMergeQueueFixCIExample(t *testing.T) {
	t.Parallel()
	f := queueFacts(No, Yes)
	f.Example = ""
	r, _ := MergeQueueRow(f)
	if strings.Contains(r.Detail, "on:") || strings.Contains(r.Detail, "for example") {
		t.Errorf("no example given, but %q", r.Detail)
	}
	f.Example = "ci: [queue_event]"
	if r, _ = MergeQueueRow(f); !strings.Contains(r.Detail, "(for example ci: [queue_event])") {
		t.Errorf("example missing: %q", r.Detail)
	}
}
