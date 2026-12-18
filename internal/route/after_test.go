package route

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

// stateFake is a git host that can read one issue's state. A number it
// doesn't know can't be read.
type stateFake struct {
	*fake
	states map[int]string
	// missing: numbers the git host answers 404 for.
	missing map[int]bool
	reads   int
	// afterRead runs once, after a read and before its answer is used.
	afterRead func()
}

func (s *stateFake) IssueState(_ context.Context, _, _ string, n int) (string, error) {
	s.reads++
	if s.missing[n] {
		return "", &github.Error{Status: 404, Path: "/issues"}
	}
	st, ok := s.states[n]
	if f := s.afterRead; f != nil {
		s.afterRead = nil
		f()
	}
	if !ok {
		return "", errors.New("404 Not Found")
	}
	return st, nil
}

// listFake is a git host without single-issue reads: an empty label lists
// every open issue.
type listFake struct {
	*fake
	all      []github.Issue
	allErr   error
	allReads int
}

func (l *listFake) OpenIssues(ctx context.Context, owner, name, label string) ([]github.Issue, error) {
	if label == "" {
		l.allReads++
		return l.all, l.allErr
	}
	return l.fake.OpenIssues(ctx, owner, name, label)
}

// orderFake has three tasks with no clashing files; #20 comes first.
func orderFake(firstBody string) *fake {
	return &fake{
		issues: []github.Issue{
			{Number: 20, Title: "Second step", Body: "Paths: b/**\n" + firstBody},
			{Number: 21, Title: "Other work", Body: "Paths: c/**"},
		},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
}

func next(t *testing.T, r *Router, agent string) Result {
	t.Helper()
	res, err := r.Next(context.Background(), "acme/app", agent)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

var _ issueStater = (*github.Client)(nil) // the real client reads one issue's state

// afterLineOf is an After line naming issues 101 to 100+n.
func afterLineOf(n int) string {
	refs := make([]string, n)
	for i := range refs {
		refs[i] = "#" + strconv.Itoa(101+i)
	}
	return "After: " + strings.Join(refs, ", ")
}

// memClosed is a ClosedStore in memory, shared by routers the way server
// copies share the database. fail makes each call an error. A reopen
// leaves a mark at clock (the database's clock; now when nil), as
// *store.DB does: a save of a read made at or before it is refused.
type memClosed struct {
	mu                         sync.Mutex
	rows                       map[string]map[int]time.Time
	marks                      map[string]map[int]time.Time
	clock                      *time.Time
	failRead, failSave, failGo bool
	saves, forgets             int
	// onRead runs during ClosedIssues, after the rows were read.
	onRead func()
}

func (m *memClosed) SaveClosedIssue(_ context.Context, repo string, n int, at time.Time, keep time.Duration, most int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failSave {
		return errors.New("database down")
	}
	key := strings.ToLower(repo)
	if mark, ok := m.marks[key][n]; ok && !at.After(mark) {
		return errReopened{}
	}
	m.saves++
	if m.rows == nil {
		m.rows = map[string]map[int]time.Time{}
	}
	if m.rows[key] == nil {
		m.rows[key] = map[int]time.Time{}
	}
	m.rows[key][n] = at
	for k, v := range m.rows[key] {
		if !v.After(at.Add(-keep)) {
			delete(m.rows[key], k)
		}
	}
	for k, v := range m.marks[key] {
		if !v.After(at.Add(-keep)) {
			delete(m.marks[key], k)
		}
	}
	if len(m.rows[key]) > most {
		t := m.rows[key]
		for len(t) > most { // drop the oldest
			oldest, first := 0, true
			for k, v := range t {
				if first || v.Before(t[oldest]) {
					oldest, first = k, false
				}
			}
			delete(t, oldest)
		}
	}
	return nil
}

func (m *memClosed) ClosedIssues(_ context.Context, repo string, since time.Time, most int) (map[int]time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failRead {
		return nil, errors.New("database down")
	}
	out := map[int]time.Time{}
	for n, at := range m.rows[strings.ToLower(repo)] {
		if at.After(since) && len(out) < most {
			out[n] = at
		}
	}
	if f := m.onRead; f != nil {
		m.onRead = nil
		m.mu.Unlock()
		f()
		m.mu.Lock()
	}
	return out, nil
}

func (m *memClosed) ForgetClosedIssue(_ context.Context, repo string, n int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failGo {
		return errors.New("database down")
	}
	m.forgets++
	key := strings.ToLower(repo)
	mark := now
	if m.clock != nil {
		mark = *m.clock
	}
	if at, ok := m.rows[key][n]; ok && at.After(mark) {
		mark = at
	}
	delete(m.rows[key], n)
	if m.marks == nil {
		m.marks = map[string]map[int]time.Time{}
	}
	if m.marks[key] == nil {
		m.marks[key] = map[int]time.Time{}
	}
	m.marks[key][n] = mark
	return nil
}

// errReopened is memClosed's refusal of a read made before a reopen.
type errReopened struct{}

func (errReopened) Error() string       { return "reopened after the read" }
func (errReopened) IssueReopened() bool { return true }

func (m *memClosed) has(n int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.rows["acme/app"][n]
	return ok
}

// closedCopy is one server copy: a router on the shared git host and
// database, at clock.
func closedCopy(t *testing.T, sf *stateFake, db ClosedStore, clock *time.Time) *Router {
	t.Helper()
	r := newRouter(t, sf.fake)
	r.Src = sf
	if db != nil {
		r.Closed = db
	}
	r.Now = func() time.Time { return *clock }
	return r
}

// waitsOf is each task's prerequisites still open, from a fresh decision.
func waitsOf(t *testing.T, r *Router) map[int]string {
	t.Helper()
	r.Invalidate("acme/app")
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]string{}
	for _, task := range q.Tasks {
		out[task.Number] = task.WaitsFor
	}
	return out
}
