package route

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// The edited_after_label hold (trust design §7, "Task text that changed
// after it was approved"; #5319): a task's text (an issue's body, so its
// Paths: and After: lines too) counts as approved when a person with write
// access adds the task label or edits it; a task made in a source that
// doesn't report its text (Mergepace's own list, a webhook task) counts as
// approved as it is. When someone without write access edits it after
// that, or its access can't be read, the task isn't handed out or claimed
// until a person with write access labels or edits it again. The webhook
// saves what each label and edit says (TaskTexts); the router compares the
// text it reads with the approved one, so an edit whose delivery never
// came holds the task too ("someone" edited it). A task with no saved row
// yet (labelled before rows were kept) has its text as it reads saved as
// approved the first time the router sees it: holding every such task
// would stop all work (planner's decision on #5319). A text that differs
// from one a person approved after the task, as listed, last changed is
// the list's older read, not an edit (#5374): the list is cached, and an
// edit after that approval changes the task again, so a newer read shows
// it. Both times are the git host's (the listed updated_at and the
// approved text's updated_at as read for the approval), never the server's
// clock against the git host's (#5503).

// SkipEditedAfterLabel is a Skip.Kind and a task_held Detail: the task's
// text changed after it was labelled, by someone without write access or
// someone who can't be identified.
const SkipEditedAfterLabel = "edited_after_label"

// TaskText is what is saved about one task's text (TaskTextStore).
type TaskText struct {
	// Approved is the TextKey of the text that counts as approved, ""
	// when none does yet.
	Approved string
	// ApprovedBy is the person with write access who approved it, at
	// ApprovedAt ("" when Mergepace saved it as it first read it), or
	// that text plus the "After: #N" line Mergepace added for a push-only
	// run (web's addAfterLine): only a wait, never other text.
	ApprovedBy string
	ApprovedAt time.Time
	// ApprovedHostAt is the git host's time of the approved text (the
	// task's updated_at as read for the approval), zero when it isn't
	// known: a listed task's time is compared with this one, never with
	// ApprovedAt, which may be the server's clock (#5503).
	ApprovedHostAt time.Time
	// Held: someone without write access, or whose access couldn't be
	// read, edited it after it was approved; EditedBy is their login, ""
	// when not known.
	Held     bool
	EditedBy string
}

// TaskTextStore keeps the approved text of tasks (*store.DB through the
// server's adapter): saved per repository and task, so every server copy
// and a restart hold the same tasks.
type TaskTextStore interface {
	// TaskTexts reads what is saved about those of tasks that have a row.
	// Every task asked about is read: one missing from the answer has no
	// row (and counts as first seen), so a store that can't read them all
	// returns an error, and they are all held (#5370).
	TaskTexts(ctx context.Context, repo string, tasks []string) (map[string]TaskText, error)
	// SeenTaskTexts saves, for each task (ref → TextKey) with no row yet,
	// that text as approved; a task with a row keeps it.
	SeenTaskTexts(ctx context.Context, repo string, texts map[string]string, at time.Time) error
	// ApproveTaskText saves that by, with write access, labelled or edited
	// task when its text had the TextKey key, at at: it is approved, and a
	// hold ends. hostAt is the git host's time of that text (its
	// updated_at as read for the approval), zero when it isn't known.
	ApproveTaskText(ctx context.Context, repo, task, key, by string, at, hostAt time.Time) error
	// HoldTaskText saves that by ("" when not known) edited task at at
	// without write access, or with access that couldn't be read.
	HoldTaskText(ctx context.Context, repo, task, by string, at time.Time) error
}

// TextKey is the key a task's text is saved and compared by: the text
// hashed, with line ends made the same (a host may send "\r\n").
func TextKey(text string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(text, "\r\n", "\n")))
	return hex.EncodeToString(sum[:])
}

// someone stands for an editor who can't be identified.
const someone = "someone"

// EditedAfterLabelWaits is a held task's Queued.WaitsFor and its Skip.With:
// who edited it (a login, "" when it can't be identified) and what
// releases it.
func EditedAfterLabelWaits(by string) string {
	return "Edited by " + editorName(by) + " after it was labelled; a maintainer re-adds the label, or presses Accept on the task's page, to use it"
}

// editedUnreadWaits is a task's wait while the saved texts can't be read.
const editedUnreadWaits = "Mergepace can't read whether its text changed after it was labelled; it is checked again on the next call"

// editorName is by as shown: a login, kept to the characters logins have
// (it is outside text), or "someone".
func editorName(by string) string {
	by = strings.TrimSpace(by)
	if by == "" || len(by) > 64 {
		return someone
	}
	for _, c := range by {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '[' || c == ']' || c == '.') {
			return someone
		}
	}
	return by
}

// editedHold is why a task is held as edited after it was labelled.
type editedHold struct {
	by     string // the editor's login, "" when not known
	unread bool   // the saved texts couldn't be read
}

// markEdited returns tasks with edited set on those held as edited after
// they were labelled (see the top of this file). Only tasks whose source
// reports their text (textKey) can be held. Tasks with no row yet have
// their text saved as approved. When the saved texts can't be read, every
// such task is held (fail closed); with no TaskTexts set, none is. The list
// is copied before it is marked (the cached list stays as read).
func (r *Router) markEdited(ctx context.Context, repo string, tasks []Task) []Task {
	if r.TaskTexts == nil {
		return tasks
	}
	var refs []string
	for _, t := range tasks {
		if t.textKey != "" {
			refs = append(refs, t.Ref)
		}
	}
	if len(refs) == 0 {
		return tasks
	}
	saved, err := r.TaskTexts.TaskTexts(ctx, repo, refs)
	if err != nil {
		r.logger().Warn("route: the approved task texts can't be read; tasks from the git host are held", "repo", repo, "err", err)
	}
	out := make([]Task, len(tasks))
	copy(out, tasks)
	seen := map[string]string{}
	for i, t := range out {
		if t.textKey == "" {
			continue
		}
		if err != nil {
			out[i].edited = &editedHold{unread: true}
			continue
		}
		tt, ok := saved[t.Ref]
		switch {
		case !ok:
			seen[t.Ref] = t.textKey
		case tt.Held:
			out[i].edited = &editedHold{by: tt.EditedBy}
		case tt.Approved != t.textKey && !listedBefore(t, tt):
			// Changed while no delivery said who changed it: the editor
			// can't be identified.
			out[i].edited = &editedHold{}
		}
	}
	if len(seen) > 0 {
		if err := r.TaskTexts.SeenTaskTexts(ctx, repo, seen, r.now()); err != nil {
			r.logger().Warn("route: couldn't save the text of tasks seen for the first time; saved on a later read", "repo", repo, "err", err)
		}
	}
	return out
}

// listedBefore reports whether t, as listed, was read before the text a
// person approved in tt: the task last changed (t.updated) before the git
// host's time of that text (tt.ApprovedHostAt), so the list holds the text
// from before it (a writer's edit the cached list hasn't read yet), not an
// edit made after it. Both are the git host's times; the approval's own
// time (ApprovedAt, the server's clock for an Accept press) is never
// compared (#5503). A text saved with no person's approval (as Mergepace
// first read it), a host time that isn't known (a row from before it was
// saved), or the same time, says nothing: the text counts as edited (fail
// closed).
func listedBefore(t Task, tt TaskText) bool {
	return tt.ApprovedBy != "" && !tt.ApprovedHostAt.IsZero() && !t.updated.IsZero() && t.updated.Before(tt.ApprovedHostAt)
}

// editedSkip is the Skip for t, held as edited after it was labelled. Its
// key changes with the text, so each new edit is a new hold.
func editedSkip(t Task) Skip {
	return Skip{Task: t.Ref, Kind: SkipEditedAfterLabel, With: editedWaits(t), heldKey: t.textKey}
}

// editedWaits is t's Queued.WaitsFor.
func editedWaits(t Task) string {
	if t.edited != nil && t.edited.unread {
		return editedUnreadWaits
	}
	by := ""
	if t.edited != nil {
		by = t.edited.by
	}
	return EditedAfterLabelWaits(by)
}

// editedReason is claim_task's answer when t is held as edited after it was
// labelled.
func editedReason(t Task) string {
	if t.edited != nil && t.edited.unread {
		return t.Ref + " isn't handed out now: " + editedUnreadWaits + ". Pick another task, or try again in a minute."
	}
	return t.Ref + " isn't handed out: " + editedWaits(t) + ". Pick another task, or stop."
}

// claimEdited is claim_task's refusal for task when it is held as edited
// after it was labelled (ok true). The task is looked up in the cached
// list; one the cached list doesn't hold is refused only when its saved
// row says it is held (an edit the webhook saw), which needs no read of the
// git host.
func (r *Router) claimEdited(ctx context.Context, repo, task string, paths []string) (Result, bool, error) {
	if r.TaskTexts == nil {
		return Result{}, false, nil
	}
	tasks, _, err := r.readTasks(ctx, repo, false)
	if err != nil {
		return Result{}, false, hostErr(err)
	}
	t := Task{Ref: task}
	found := false
	for _, x := range tasks {
		if x.Ref == task {
			t, found = x, true
			break
		}
	}
	if found {
		t = r.markEdited(ctx, repo, []Task{t})[0]
	} else {
		saved, err := r.TaskTexts.TaskTexts(ctx, repo, []string{task})
		if err != nil {
			r.logger().Warn("route: the approved text of a task can't be read; its claim is refused", "repo", repo, "task", task, "err", err)
			t.edited = &editedHold{unread: true}
		} else if tt, ok := saved[task]; ok && tt.Held {
			t.edited = &editedHold{by: tt.EditedBy}
		}
	}
	if t.edited == nil {
		return Result{}, false, nil
	}
	asked := Task{Ref: task, Paths: paths}
	return Result{Status: Wait, Why: NoFreeTask, Reason: editedReason(t), Task: &asked, Skipped: []Skip{editedSkip(t)}}, true, nil
}
