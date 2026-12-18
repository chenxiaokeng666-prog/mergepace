package web

import (
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// keptAnswer is a decision and when it was made.
type keptAnswer struct {
	ans mergeAnswer
	at  time.Time
}

// keptAnswersMax bounds the kept decisions, all repositories together
// (bounded like checkQueue.last).
const keptAnswersMax = 10 * checkQueued

// keptAnswers holds the kept decisions (under checkQueue.mu) by repository
// (lower case) and then pull request, as the Rules page holds its reads
// (rulesFactsIndex), so a change in one repository looks only at that
// repository's decisions.
type keptAnswers struct {
	byRepo map[string]map[int]keptAnswer
	n      int // decisions kept, all repositories together (keptAnswersMax)
}

func (x *keptAnswers) get(repo string, pr int) (keptAnswer, bool) {
	a, ok := x.byRepo[strings.ToLower(repo)][pr]
	return a, ok
}

// put keeps a as pull request pr's decision; at keptAnswersMax every
// decision is dropped first (the dispatcher and the checks read again).
func (x *keptAnswers) put(repo string, pr int, a keptAnswer) {
	key := strings.ToLower(repo)
	m := x.byRepo[key]
	if _, ok := m[pr]; !ok && x.n >= keptAnswersMax {
		*x = keptAnswers{}
		m = nil
	}
	if m == nil {
		if x.byRepo == nil {
			x.byRepo = map[string]map[int]keptAnswer{}
		}
		m = map[int]keptAnswer{}
		x.byRepo[key] = m
	}
	if _, ok := m[pr]; !ok {
		x.n++
	}
	m[pr] = a
}

// del drops pull request pr's decision, and repo's map once it is empty.
func (x *keptAnswers) del(repo string, pr int) {
	key := strings.ToLower(repo)
	m := x.byRepo[key]
	if _, ok := m[pr]; !ok {
		return
	}
	delete(m, pr)
	x.n--
	if len(m) == 0 {
		delete(x.byRepo, key)
	}
}

// delRepo drops all of repo's decisions.
func (x *keptAnswers) delRepo(repo string) {
	key := strings.ToLower(repo)
	x.n -= len(x.byRepo[key])
	delete(x.byRepo, key)
}

// keptDropsMax bounds the drops remembered (bounded like keptAnswers).
const keptDropsMax = checkQueued

// keptDrops remembers when kept decisions were dropped, under
// checkQueue.mu. A decision whose Checked (when it began reading) is before
// the last drop of its pull request or of its head was begun on facts the
// drop says are old, and isn't kept.
type keptDrops struct {
	pr    map[string]time.Time // "repo#pr" → last drop
	head  map[string]time.Time // "repo@sha" → last drop
	floor time.Time            // decisions begun before it aren't kept: drops before it were forgotten
}

func dropHeadKey(repo, sha string) string { return strings.ToLower(repo) + "@" + sha }

// note records a drop at now; with too many remembered, those are
// forgotten and every decision begun before now is refused instead (it is
// read again, never kept stale).
func (d *keptDrops) note(key string, head bool, now time.Time) {
	m := &d.pr
	if head {
		m = &d.head
	}
	if len(d.pr)+len(d.head) >= keptDropsMax {
		d.pr, d.head, d.floor = nil, nil, now
		m = &d.pr
		if head {
			m = &d.head
		}
	}
	if *m == nil {
		*m = map[string]time.Time{}
	}
	(*m)[key] = now
}

// stale reports whether a decision of repo's pull request pr on head, begun
// at begun, started before a drop that concerns it.
func (d *keptDrops) stale(repo string, pr int, head string, begun time.Time) bool {
	return begun.Before(d.floor) || begun.Before(d.pr[checkKey(repo, pr)]) || begun.Before(d.pr[strings.ToLower(repo)]) || begun.Before(d.head[dropHeadKey(repo, head)])
}

// ---- Kept decisions (for the dispatcher) -----------------------------------

// keepAnswer remembers ans as its pull request's latest decision, stamped
// with when it was made (it may come from decideMerge's short cache).
func (s *Server) keepAnswer(ans mergeAnswer) {
	if ans.PR <= 0 || ans.Head == "" {
		return
	}
	at := ans.Checked
	if at.IsZero() {
		at = s.Now()
	}
	q := s.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	if !ans.Checked.IsZero() && q.dropped.stale(ans.Repo, ans.PR, ans.Head, ans.Checked) {
		return // begun before an event changed it: the next decision reads again
	}
	// A re-kept decision for the same head keeps authorClaimed (set when the
	// merge brake held it, noteAuthorClaimed); a new head starts over.
	if old, ok := q.answers.get(ans.Repo, ans.PR); ok && old.ans.Head == ans.Head && old.ans.authorClaimed && !ans.byAgent {
		ans.authorClaimed = true
	}
	q.answers.put(ans.Repo, ans.PR, keptAnswer{ans: ans, at: at})
}

// firstSeen records what decision ans saw at now (a conflict, CI stopped,
// allowed) on its head and returns since when each has been seen on that
// head: now the first time, the earlier time while it lasts, zero when it
// isn't seen. A new head starts over. The drop functions leave these alone,
// so an event that drops the kept decision doesn't reset them.
//
// Without a kept time in memory (a restart, or another server copy answered
// before) the time is read from the stuck_seen events, which every copy
// shares, so a restart doesn't start the clock again (#2848). A start or end
// is recorded as such an event once.
func (s *Server) firstSeen(repo string, pr int, head string, conflict, ciStopped, allowed bool, stoppedFrom, now time.Time) (conflictAt, ciStoppedAt, allowedAt time.Time) {
	q := s.queue()
	key := checkKey(repo, pr)
	q.mu.Lock()
	defer q.mu.Unlock()
	old, ok := q.since[key]
	if !ok || old.head != head {
		old = seenSince{}
		// Not in memory: what the events say, only when something is seen
		// now or was recorded (read once per such decision).
		old.conflict, old.ciStopped, old.allowed = events.ReadStuckSince(s.Events.KeptLonger(repo), pr, head)
	}
	record := func(what events.StuckWhat, seen bool, was, at time.Time) {
		if seen != !was.IsZero() {
			s.Events.Add(events.Event{Repo: repo, Kind: events.StuckSeen, PR: pr, At: at, Detail: events.StuckSeenDetail(head, what, seen)})
		}
	}
	since := func(seen bool, was time.Time) time.Time {
		if !seen {
			return time.Time{}
		}
		if !was.IsZero() && was.Before(now) {
			return was
		}
		return now
	}
	// A stop counts from when the run was cancelled (stoppedFrom, when it
	// is known and not in the future), not from when a decision first saw
	// it: a cancel nobody decided on at once is dated by the cancel.
	stopWas := old.ciStopped
	if ciStopped && !stoppedFrom.IsZero() && stoppedFrom.Before(now) && (stopWas.IsZero() || stoppedFrom.Before(stopWas)) {
		stopWas = stoppedFrom
	}
	conflictAt, ciStoppedAt, allowedAt = since(conflict, old.conflict), since(ciStopped, stopWas), since(allowed, old.allowed)
	record(events.StuckConflict, conflict, old.conflict, now)
	record(events.StuckCIStopped, ciStopped, old.ciStopped, ciStoppedAt)
	record(events.StuckAllowed, allowed, old.allowed, now)
	if conflictAt.IsZero() && ciStoppedAt.IsZero() && allowedAt.IsZero() {
		delete(q.since, key)
		return conflictAt, ciStoppedAt, allowedAt
	}
	if q.since == nil || (!ok && len(q.since) >= 10*checkQueued) { // bounded like answers
		q.since = map[string]seenSince{}
	}
	q.since[key] = seenSince{head: head, conflict: conflictAt, ciStopped: ciStoppedAt, allowed: allowedAt, at: now}
	return conflictAt, ciStoppedAt, allowedAt
}

// noteBuilders remembers who built pull request pr, as a decision at now
// under Only another person found them (b), for the hand-outs, the pace
// and notifications (builtOf, #2124). known false (the rule is off, or who
// built it couldn't be read) forgets them: who built it is then not known,
// never "nobody".
func (s *Server) noteBuilders(repo string, pr int, b builtFor, known bool, now time.Time) {
	q := s.queue()
	key := checkKey(repo, pr)
	q.mu.Lock()
	defer q.mu.Unlock()
	if !known {
		delete(q.built, key)
		return
	}
	if _, ok := q.built[key]; q.built == nil || (!ok && len(q.built) >= 10*checkQueued) { // bounded like answers
		q.built = map[string]seenBuilt{}
	}
	kept := builtFor{repoID: b.repoID, head: strings.ToLower(strings.TrimSpace(b.head)), logins: make(map[string]bool, len(b.logins)), ids: make(map[int64]bool, len(b.ids))}
	for l := range b.logins {
		kept.logins[strings.ToLower(strings.TrimSpace(l))] = true
	}
	for id := range b.ids {
		if id > 0 {
			kept.ids[id] = true
		}
	}
	q.built[key] = seenBuilt{builtFor: kept, at: now}
}

// builtOf says whether login is one of who built pull request pr in
// repo, for login's reviews on it (reviews), as its latest decision found
// them (noteBuilders). known is false, the safe side, when none is kept;
// when it was kept for another repository than rid (one made again under
// the same name), or rid can't be read; when none of reviews is on the
// head it was kept for, or one recorded since the decision is on another
// head (a new push: its builders aren't known until the next decision);
// or when login matches no builder by login and its account ID can't be
// told (idOf, asked only then: 0 when not known), while builders' IDs are
// kept: a builder who renamed their account keeps their ID. An app's
// account ("…[bot]") is matched by login only. A builder
// matches by account ID first, then by login (nothing looser than
// either).
func (s *Server) builtOf(repo string, rid repoIDRead, pr int, login string, reviews []reviewOn, idOf func() int64) (built, known bool) {
	if rid.byID && rid.id == "" {
		return false, false
	}
	q := s.queue()
	q.mu.Lock()
	b, ok := q.built[checkKey(repo, pr)]
	q.mu.Unlock()
	if !ok || b.repoID != rid.key() || !onHead(b, reviews) {
		return false, false
	}
	l := strings.ToLower(strings.TrimSpace(login))
	if b.logins[l] {
		return true, true
	}
	// An app's account ("…[bot]") is matched by login: nobody else can
	// take it over, so it needs no ID (as trusted reviewers, no lookup).
	if len(b.ids) == 0 || strings.HasSuffix(l, "[bot]") {
		return false, true
	}
	id := int64(0)
	if idOf != nil {
		id = idOf()
	}
	if id <= 0 {
		return false, false
	}
	return b.ids[id], true
}

// onHead says whether reviews are on the head b was kept for: at least
// one is, and none recorded at or after its decision is on another head.
// A review recorded before the decision on another commit was on an
// earlier head, which the decision had already moved past.
func onHead(b seenBuilt, reviews []reviewOn) bool {
	on := false
	for _, r := range reviews {
		same := sameHead(r.commit, b.head)
		if !same && !r.at.Before(b.at) {
			return false
		}
		on = on || same
	}
	return on
}

// sameHead says whether commit (head itself, or at least its first 7
// characters) is head.
func sameHead(commit, head string) bool {
	commit = strings.ToLower(strings.TrimSpace(commit))
	return head != "" && (commit == head || len(commit) >= 7 && strings.HasPrefix(head, commit))
}

// builderReview says whether a review by login on pull request pr in repo
// (reviews: login's reviews on it, as builtOf takes them) leaves no
// verdict under policy, as the merge rules leave it out (#2124): with Only
// another person on, it is by one of who built the pull request
// (builtOf). unknown is the answer when who built it isn't known.
func (s *Server) builderReview(policy mergerule.Policy, repo string, rid repoIDRead, pr int, login string, reviews []reviewOn, idOf func() int64, unknown bool) bool {
	if !policy.Review.OtherPerson {
		return false
	}
	built, known := s.builtOf(repo, rid, pr, login, reviews, idOf)
	if !known {
		return unknown
	}
	return built
}

// keptDecision returns pull request pr's latest decision and when it was
// made, if one is kept.
func (s *Server) keptDecision(repo string, pr int) (mergeAnswer, time.Time, bool) {
	q := s.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	a, ok := q.answers.get(repo, pr)
	return a.ans, a.at, ok
}

// dropAnswer forgets pull request pr's kept decision.
func (s *Server) dropAnswer(repo string, pr int) {
	q := s.queue()
	q.mu.Lock()
	q.answers.del(repo, pr)
	q.dropped.note(checkKey(repo, pr), false, s.now())
	q.mu.Unlock()
	s.dropRulesFacts(repo, pr) // the Rules page's own read is as old
}

// dropAnswers forgets every kept decision of repo.
func (s *Server) dropAnswers(repo string) {
	q := s.queue()
	q.mu.Lock()
	q.answers.delRepo(repo)
	q.dropped.note(strings.ToLower(repo), false, s.now()) // a decision begun before the rules changed
	q.mu.Unlock()
	s.forgetRulesFacts(repo) // the Rules page's own reads are as old
}

// dropHeadAnswers forgets repo's kept decisions for head sha. It looks
// only at repo's decisions.
func (s *Server) dropHeadAnswers(repo, sha string) {
	if sha == "" {
		return
	}
	q := s.queue()
	q.mu.Lock()
	for pr, a := range q.answers.byRepo[strings.ToLower(repo)] {
		if a.ans.Head == sha {
			q.answers.del(repo, pr)
		}
	}
	q.dropped.note(dropHeadKey(repo, sha), true, s.now())
	q.mu.Unlock()
	s.dropHeadRulesFacts(repo, sha) // the Rules page's own reads are as old
}

// checkWaiting reports whether pull request pr's check is queued or being
// made now.
func (s *Server) checkWaiting(repo string, pr int) bool {
	q := s.queue()
	key := checkKey(repo, pr)
	q.mu.Lock()
	defer q.mu.Unlock()
	_, due := q.due[key]
	return due || q.running[key]
}
