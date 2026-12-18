package setupcheck

import (
	"errors"
	"strings"

	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/wording"
)

// KeyMergeQueue is the row "Pull requests merge through the merge queue"
// (launch design, "From 1 agent to 1,000 or more", item 1, "Batching
// through the code host's own queue"; #723). It isn't one of Rows' rows: the
// facts it needs (merge.queue in force, the queues the server has, what
// runs on the queue's events) are gathered where they are kept, from what
// Mergepace already reads, and the Setup page adds it. It shows only while
// merge.queue names a queue.
const KeyMergeQueue = "merge_queue"

// The merge queue row's Problem names.
const (
	// ProblemMergeQueueUnknown: merge.queue names no queue the server has.
	ProblemMergeQueueUnknown = "merge_queue_unknown"
	// ProblemMergeQueueMissing: the repository's CI or Mergepace's own
	// check doesn't run on the queue's events, so the queue would stall.
	ProblemMergeQueueMissing = "merge_queue_missing"
)

// MergeQueue are the facts about one repository's merge queue. A fact
// nobody filled in is NotRead, so it is never taken as done.
type MergeQueue struct {
	// Host is the code host's name ("" reads "the code host").
	Host string
	// Queue is merge.queue as written ("" or mergerule.QueueOff: none).
	Queue string
	// Title is the queue's title from its adapter's Spec, e.g. "GitHub
	// merge queue"; "" when Queue names no queue the server has (Names
	// lists those it has).
	Title string
	Names []string
	// Event is the code host's name for the events its queue sends, e.g.
	// "merge_group" (the adapter's word, so nothing here names a vendor).
	Event string
	// Example is a short example of making CI run on Event, in the code
	// host's words (the adapter's CIExample); "" when it has none.
	Example string
	// CI is Yes when the repository's CI runs on Event, No when it doesn't,
	// NotRead when that isn't known yet.
	CI Check
	// OwnCheck is the same for Mergepace's own check, named CheckName.
	OwnCheck  Check
	CheckName string
}

// on reports whether f's merge.queue asks for a queue at all.
func (f MergeQueue) on() bool {
	q := strings.TrimSpace(f.Queue)
	return q != "" && q != mergerule.QueueOff
}

func (f MergeQueue) vars() []string {
	event := strings.TrimSpace(f.Event)
	if event == "" {
		event = "merge queue"
	}
	check := strings.TrimSpace(f.CheckName)
	if check == "" {
		check = "Mergepace"
	}
	example := ""
	if e := strings.TrimSpace(f.Example); e != "" {
		example = " (for example " + e + ")"
	}
	names := make([]string, len(f.Names))
	for i, n := range f.Names {
		names[i] = `"` + n + `"`
	}
	list := wording.OrList(names)
	if list == "" {
		list = "a merge queue this server has" // none registered: say so, never a blank
	}
	return with(vars(Facts{Host: f.Host, CheckName: check}),
		"{queue}", f.Title, "{name}", strings.TrimSpace(f.Queue), "{names}", list, "{event}", event, "{example}", example)
}

// fixes are the steps still missing, in plain words: one for CI and one
// for Mergepace's check, each only when it is known not to run on Event.
func (f MergeQueue) fixes(v []string) []string {
	var out []string
	if f.CI == No {
		out = append(out, say("merge_queue.fix.ci", v...))
	}
	if f.OwnCheck == No {
		out = append(out, say("merge_queue.fix.check", v...))
	}
	return out
}

// MergeQueueRow is the merge queue's Setup row, while merge.queue names a
// queue (no row while it is off). A name the server has no queue for is a
// problem: it counts as off (mergerule.Policy.QueueIn), and the row says
// so and what to set. A queue that CI or Mergepace's check doesn't run on
// is a problem with what to add; one that couldn't be checked is unknown,
// never done.
func MergeQueueRow(f MergeQueue) (Row, bool) {
	if !f.on() {
		return Row{}, false
	}
	v := f.vars()
	if f.Title == "" {
		return problem(KeyMergeQueue, ProblemMergeQueueUnknown, v, ProblemMergeQueueUnknown+".detail"), true
	}
	if fix := f.fixes(v); len(fix) > 0 {
		return problem(KeyMergeQueue, ProblemMergeQueueMissing, with(v, "{fix}", strings.Join(fix, " ")), ProblemMergeQueueMissing+".detail"), true
	}
	if f.CI != Yes || f.OwnCheck != Yes {
		return unknown(KeyMergeQueue, v), true
	}
	return done(KeyMergeQueue, v, say("merge_queue.detail", v...)), true
}

// MergeQueueRefusal says why merge.queue can't be turned on to f.Queue now,
// in words that say what to do; nil when it can, or when f turns it off
// (turning it off is never refused). It is refused for a name the server
// has no queue for, and unless both the repository's CI and Mergepace's own
// check are known to run on the queue's events: one that isn't known yet
// is refused too (fail closed), since a queue they don't run on stalls.
// The same answer says whether a queue already set may be used: while it
// isn't nil, pull requests merge as without a queue, as the row says.
func MergeQueueRefusal(f MergeQueue) error {
	if !f.on() {
		return nil
	}
	v := f.vars()
	if f.Title == "" {
		return errors.New(say("merge_queue.refused.name", v...))
	}
	if fix := f.fixes(v); len(fix) > 0 {
		return errors.New(say("merge_queue.refused", with(v, "{fix}", strings.Join(fix, " "))...))
	}
	if f.CI != Yes || f.OwnCheck != Yes {
		return errors.New(say("merge_queue.refused.unread", v...))
	}
	return nil
}
