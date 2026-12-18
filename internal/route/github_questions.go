package route

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// issueCommenter is the optional part of a Source that reads an issue's
// comments, oldest first (the GitHub client is one).
type issueCommenter interface {
	IssueComments(ctx context.Context, owner, name string, number int) ([]github.Comment, error)
}

// recentLabelled is the optional part of a Source that lists, in one
// bounded read, the n most recently updated open issues and pull requests
// carrying a label, newest first (the GitHub client is one).
type recentLabelled interface {
	RecentLabelled(ctx context.Context, owner, name, label string, n int) ([]github.Issue, error)
}

// maxQuestionLookups bounds the write-access lookups one QuestionsWaiting
// read makes for accounts not known yet; an issue whose check would need
// more isn't read this time, and the read says it couldn't read them all.
const maxQuestionLookups = 100

// errQuestionsUnreadable is QuestionsWaiting's error for a code host that
// can't list recently updated labelled issues, read comments or write
// access.
var errQuestionsUnreadable = errors.New("this code host can't list labelled issues by last update, read their comments or who may write, so questions can't be checked")

// errQuestionLookups is QuestionsWaiting's error when the lookups ran out
// before every issue was checked.
var errQuestionLookups = errors.New("too many accounts asked questions to check them all in one read")

// QuestionsWaiting lists, for the maxQuestions most recently updated open
// issues and pull requests of repo carrying label (one read), those with a comment starting "Question:" written by an
// account with write access (a permission lookup, kept in the WriterCache
// as for tasks; an account without write access, whatever GitHub lists it
// as, never counts), each with the newest such comment's time. Comment text
// is never kept or passed on. Any read that fails, a lookup included, fails
// the whole read, so the caller can't take a missing question for none.
func (g GitHubIssues) QuestionsWaiting(ctx context.Context, repo, label string) ([]Question, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, nil
	}
	reader, ok := g.Src.(issueCommenter)
	trust, ok2 := g.Src.(IssueTrust)
	recent, ok3 := g.Src.(recentLabelled)
	if !ok || !ok2 || !ok3 {
		return nil, errQuestionsUnreadable
	}
	owner, name, _ := strings.Cut(repo, "/")
	// Most recently updated first: a new "Question:" updates its issue, so
	// one on an older issue is still read. Pull requests count too (a
	// builder fixing one that closes no issue asks there).
	issues, err := recent.RecentLabelled(ctx, owner, name, label, maxQuestions)
	if err != nil {
		return nil, err
	}
	var labelled []github.Issue
	for _, is := range issues {
		for _, l := range is.Labels {
			if strings.EqualFold(strings.TrimSpace(l.Name), label) {
				labelled = append(labelled, is)
				break
			}
		}
	}
	labelled = labelled[:min(len(labelled), maxQuestions)]
	cache := g.Writers
	if cache == nil {
		cache = sharedWriters
	}
	w := questionWriters{trustCheck: trustCheck{src: trust, host: g.Src, cache: cache, owner: owner, name: name, writer: map[string]bool{}}}
	var out []Question
	for _, is := range labelled {
		comments, err := reader.IssueComments(ctx, owner, name, is.Number)
		if err != nil {
			return nil, err
		}
		for i := len(comments) - 1; i >= 0; i-- {
			c := comments[i]
			if !strings.HasPrefix(strings.TrimSpace(c.Body), "Question:") || strings.TrimSpace(c.User.Login) == "" {
				continue
			}
			ok, err := w.mayWrite(ctx, c.User.Login)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, Question{Ref: "#" + strconv.Itoa(is.Number), At: c.CreatedAt})
				break
			}
		}
	}
	return out, nil
}

// questionWriters is the tasks' write-access check (trustCheck's answers
// and WriterCache) for one QuestionsWaiting read, with a failed lookup
// returned rather than read as no, and at most maxQuestionLookups lookups.
type questionWriters struct {
	trustCheck
	lookups int
}

// mayWrite says whether login has write access or more: from this read's
// answers, then the WriterCache, then a lookup (kept in both).
func (w *questionWriters) mayWrite(ctx context.Context, login string) (bool, error) {
	key := strings.ToLower(strings.TrimSpace(login))
	if ok, seen := w.writer[key]; seen {
		return ok, nil
	}
	ck := writerKey{w.host, strings.ToLower(w.owner), strings.ToLower(w.name), key}
	if ok, found := w.cache.get(ck); found {
		w.writer[key] = ok
		return ok, nil
	}
	if w.lookups >= maxQuestionLookups {
		return false, errQuestionLookups
	}
	w.lookups++
	perm, _, err := w.src.Permission(ctx, w.owner, w.name, login)
	if err != nil {
		return false, err
	}
	ok := perm == "admin" || perm == "maintain" || perm == "write"
	w.writer[key] = ok
	w.cache.put(ck, ok)
	return ok, nil
}

// mergedLinker is the optional part of a Source that lists when each pull
// request that names an issue was merged (the GitHub client is one).
type mergedLinker interface {
	MergedLinkedPulls(ctx context.Context, owner, name string, number int) ([]time.Time, error)
}

// labelRemover is the optional part of a Source that removes a label from
// an issue (the GitHub client is one).
type labelRemover interface {
	RemoveIssueLabel(ctx context.Context, owner, name string, number int, label string) error
}

// labelTimer is the optional part of a Source that finds when a label was
// last added to an issue, and by whom (the GitHub client is one).
type labelTimer interface {
	LastLabelled(ctx context.Context, owner, name string, number int, label string) (github.LabelEvent, bool, error)
}

// errPlansUnreadable is PlansWaiting's error for a code host that can't
// list recently updated labelled issues, tell when a label was added or
// who may write.
var errPlansUnreadable = errors.New("this code host can't list labelled issues by last update, tell when a label was added or who may write, so plans can't be checked")

// PlansWaiting lists, for the maxQuestions most recently updated open
// issues of repo carrying label (one read; pull requests aren't planned),
// those whose label was last added by an account with write access (a
// permission lookup, kept in the WriterCache as for tasks; an account
// without write access, whatever GitHub lists it as, never counts), each
// with when it was added. Nothing an issue says is kept or passed on. Any
// read that fails, a lookup included, fails the whole read, so the caller
// can't take a missing plan for none.
func (g GitHubIssues) PlansWaiting(ctx context.Context, repo, label string) ([]Plan, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, nil
	}
	timer, ok := g.Src.(labelTimer)
	trust, ok2 := g.Src.(IssueTrust)
	recent, ok3 := g.Src.(recentLabelled)
	if !ok || !ok2 || !ok3 {
		return nil, errPlansUnreadable
	}
	owner, name, _ := strings.Cut(repo, "/")
	issues, err := recent.RecentLabelled(ctx, owner, name, label, maxQuestions)
	if err != nil {
		return nil, err
	}
	cache := g.Writers
	if cache == nil {
		cache = sharedWriters
	}
	w := questionWriters{trustCheck: trustCheck{src: trust, host: g.Src, cache: cache, owner: owner, name: name, writer: map[string]bool{}}}
	var out []Plan
	n := 0
	for _, is := range issues {
		if is.PullRequest != nil || !issueHasLabel(is.Labels, label) {
			continue
		}
		if n++; n > maxQuestions {
			break
		}
		ev, found, err := timer.LastLabelled(ctx, owner, name, is.Number, label)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		ok, err := w.mayWrite(ctx, ev.Login)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, Plan{Ref: "#" + strconv.Itoa(is.Number), At: ev.At})
		}
	}
	return out, nil
}

// AskedSince lists, for the maxQuestions most recently updated open issues
// of repo carrying label (one read; pull requests are the fixer's, not
// listed here), each with when the label was last added (the issue's last
// change when GitHub doesn't say). Nothing an issue says is kept or passed
// on. Any read that fails fails the whole read, so the caller can't take a
// missing question for none.
func (g GitHubIssues) AskedSince(ctx context.Context, repo, label string) ([]Question, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return nil, nil
	}
	timer, ok := g.Src.(labelTimer)
	recent, ok2 := g.Src.(recentLabelled)
	if !ok || !ok2 {
		return nil, errAskedUnreadable
	}
	owner, name, _ := strings.Cut(repo, "/")
	issues, err := recent.RecentLabelled(ctx, owner, name, label, maxQuestions)
	if err != nil {
		return nil, err
	}
	// A source that can also read comments and who may write tells what is
	// asked and whether it's answered (#3365); without them (or when one
	// issue's comments can't be read) the label's time stands, as before.
	reader, canRead := g.Src.(issueCommenter)
	trust, canTrust := g.Src.(IssueTrust)
	linker, _ := g.Src.(mergedLinker)
	var w *questionWriters
	if canRead && canTrust {
		cache := g.Writers
		if cache == nil {
			cache = sharedWriters
		}
		w = &questionWriters{trustCheck: trustCheck{src: trust, host: g.Src, cache: cache, owner: owner, name: name, writer: map[string]bool{}}}
	}
	var out []Question
	for _, is := range issues {
		if is.PullRequest != nil || !issueHasLabel(is.Labels, label) {
			continue
		}
		if len(out) == maxQuestions {
			break
		}
		at := is.UpdatedAt
		ev, found, err := timer.LastLabelled(ctx, owner, name, is.Number, label)
		if err != nil {
			return nil, err
		}
		if found && !ev.At.IsZero() {
			at = ev.At
		}
		ref := "#" + strconv.Itoa(is.Number)
		notTask := g.Label != nil && !issueHasLabel(is.Labels, g.Label(repo))
		if w != nil {
			if q, found := g.readQuestion(ctx, reader, linker, w, owner, name, is.Number); found {
				q.Ref = ref
				q.NotTask = notTask
				out = append(out, q)
				continue
			}
		}
		out = append(out, Question{Ref: ref, At: at, NotTask: notTask})
	}
	return out, nil
}

// readQuestion reads one issue's comments (and, when the source can, the
// pull requests that named it) for AskedSince. found is false when there is
// no question line from an account with write access, or when anything
// couldn't be read: the caller then shows the issue as waiting from when its
// label was added, never as settled.
func (g GitHubIssues) readQuestion(ctx context.Context, reader issueCommenter, linker mergedLinker, w *questionWriters, owner, name string, number int) (Question, bool) {
	comments, err := reader.IssueComments(ctx, owner, name, number)
	if err != nil {
		return Question{}, false
	}
	cs := make([]askComment, 0, len(comments))
	for _, c := range comments {
		cs = append(cs, askComment{Login: c.User.Login, At: c.CreatedAt, URL: c.HTMLURL, Body: c.Body})
	}
	var merged []time.Time
	if linker != nil {
		// Unreadable: a merged pull request can't settle it, so it stays
		// waiting (never settled by a guess).
		if merged, err = linker.MergedLinkedPulls(ctx, owner, name, number); err != nil {
			merged = nil
		}
	}
	q, found, err := openQuestion(cs, merged, func(login string) (bool, error) { return w.mayWrite(ctx, login) })
	if err != nil || !found {
		return Question{}, false
	}
	return q, true
}

// RemoveLabel removes label from the issue ref ("#12") of repo: the "remove
// needs-answer" button on a question nobody is left to answer (#3365). A
// source that can't write labels is errRemoveUnsupported; a refusal comes
// back as the source gave it (a *github.Error with 403 or 404: no Issues:
// write).
func (g GitHubIssues) RemoveLabel(ctx context.Context, repo, ref, label string) error {
	rm, ok := g.Src.(labelRemover)
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(ref), "#"))
	if !ok || err != nil || n <= 0 {
		return errRemoveUnsupported
	}
	owner, name, _ := strings.Cut(repo, "/")
	return rm.RemoveIssueLabel(ctx, owner, name, n, label)
}

// errRemoveUnsupported is RemoveLabel's error for a source that can't
// remove a label from the issue named.
var errRemoveUnsupported = errors.New("this task source can't remove a label")

// errAskedUnreadable is AskedSince's error for a code host that can't list
// recently updated labelled issues or tell when a label was added.
var errAskedUnreadable = errors.New("this code host can't list labelled issues by last update or tell when a label was added, so waiting questions can't be listed")

// issueHasLabel says whether labels has label, compared as GitHub compares
// label names.
func issueHasLabel(labels []github.Label, label string) bool {
	for _, l := range labels {
		if strings.EqualFold(strings.TrimSpace(l.Name), label) {
			return true
		}
	}
	return false
}
