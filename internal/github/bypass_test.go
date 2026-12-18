package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// bypassFake serves one repository ruleset (id 5, named M) whose GET body
// is ruleset; each PUT is kept, and GET then answers with stored (when
// set) or with what was put. mu is held through each request, so a PUT
// still being answered (onPut cancels the caller's context before the
// ruleset is set) and the read-back that follows don't race.
type bypassFake struct {
	mu      sync.Mutex
	list    string // the rulesets list
	ruleset string
	stored  string // what GitHub keeps after a PUT, when it differs
	failPut int    // answer this PUT (1-based) with 500
	// failGet answers the GET of the ruleset (1-based) with 500, and every
	// GET after it: a retried GET fails the same way, as GitHub's would.
	failGet int
	// applied: the failed PUT is kept all the same.
	applied bool
	// onPut runs at each PUT (1-based), before it answers.
	onPut func(n int)
	gets  int
	puts  []string
}

func (f *bypassFake) server(t *testing.T) *Client {
	t.Helper()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/repos/a/b/rulesets" && r.Method == http.MethodGet:
			io.WriteString(w, f.list)
		case r.URL.Path == "/repos/a/b/rulesets/5" && r.Method == http.MethodGet:
			f.gets++
			if f.failGet > 0 && f.gets >= f.failGet {
				http.Error(w, `{"message":"Server Error"}`, http.StatusInternalServerError)
				return
			}
			io.WriteString(w, f.ruleset)
		case r.URL.Path == "/repos/a/b/rulesets/5" && r.Method == http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			f.puts = append(f.puts, string(b))
			if f.onPut != nil {
				f.onPut(len(f.puts))
			}
			failed := len(f.puts) == f.failPut
			if !failed || f.applied {
				f.ruleset = string(b)
				if f.stored != "" && len(f.puts) == 1 {
					f.ruleset = f.stored
				}
			}
			if failed {
				http.Error(w, `{"message":"Server Error"}`, http.StatusInternalServerError)
				return
			}
			io.WriteString(w, `{}`)
		default:
			http.NotFound(w, r)
		}
	}))
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
}

const ownList = `[{"id":5,"name":"M","source_type":"Repository"},{"id":6,"name":"M","source_type":"Organization"}]`

func TestAdminBypassState(t *testing.T) {
	for name, c := range map[string]struct {
		list, ruleset, want string
	}{
		"none":    {`[{"id":6,"name":"M","source_type":"Organization"}]`, ``, BypassNone},
		"off":     {ownList, `{"name":"M","bypass_actors":[]}`, BypassOff},
		"on":      {ownList, `{"name":"M","bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`, BypassOn},
		"unknown": {ownList, `{"name":"M"}`, BypassUnknown},
		"null":    {ownList, `{"name":"M","bypass_actors":null}`, BypassUnknown},
	} {
		f := &bypassFake{list: c.list, ruleset: c.ruleset}
		got, err := f.server(t).AdminBypass(context.Background(), "a", "b", "M")
		if err != nil || got != c.want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, c.want)
		}
	}
}

// The bypass is added in pull_request mode, keeping the rules, targets and
// other bypass actors as they were.
func TestAllowAdminBypassAdds(t *testing.T) {
	f := &bypassFake{list: ownList, ruleset: `{"name":"M","target":"branch","enforcement":"active",` +
		`"conditions":{"ref_name":{"include":["~DEFAULT_BRANCH"],"exclude":[]}},` +
		`"rules":[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"M","integration_id":9}]}}],` +
		`"bypass_actors":[{"actor_id":1,"actor_type":"Team","bypass_mode":"always"}]}`}
	added, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M")
	if err != nil || !added {
		t.Fatalf("added %v, err %v; want added", added, err)
	}
	if len(f.puts) != 1 {
		t.Fatalf("puts: %d", len(f.puts))
	}
	put := f.puts[0]
	for _, want := range []string{
		`{"actor_id":1,"actor_type":"Team","bypass_mode":"always"}`,
		`{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}`,
		`"integration_id":9`, `"~DEFAULT_BRANCH"`, `"enforcement":"active"`,
	} {
		if !strings.Contains(put, want) {
			t.Errorf("missing %s in %s", want, put)
		}
	}
}

// An admin role already listed in pull_request mode is left alone: nothing
// is written, and nothing is added.
func TestAllowAdminBypassAlreadyThere(t *testing.T) {
	f := &bypassFake{list: ownList, ruleset: `{"name":"M","bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}]}`}
	if added, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); err != nil || added || len(f.puts) != 0 {
		t.Errorf("added %v, err %v, puts %v", added, err, f.puts)
	}
}

// An admin role listed in a wider mode (or with none, which GitHub reads
// as always) isn't taken as done: it's narrowed to pull requests, other
// actors kept as they are. That's stricter, so it isn't "added".
func TestAllowAdminBypassNarrowsWider(t *testing.T) {
	for _, admin := range []string{
		`{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}`,
		`{"actor_id":5,"actor_type":"RepositoryRole"}`,
	} {
		f := &bypassFake{list: ownList, ruleset: `{"name":"M","bypass_actors":[` + admin +
			`,{"actor_id":1,"actor_type":"Team","bypass_mode":"always"}]}`}
		if added, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); err != nil || added {
			t.Fatalf("%s: added %v, err %v; want narrowed, not added", admin, added, err)
		}
		if len(f.puts) != 1 {
			t.Fatalf("%s: puts %v", admin, f.puts)
		}
		put := f.puts[0]
		for _, want := range []string{
			`{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"pull_request"}`,
			`{"actor_id":1,"actor_type":"Team","bypass_mode":"always"}`,
		} {
			if !strings.Contains(put, want) {
				t.Errorf("%s: missing %s in %s", admin, want, put)
			}
		}
		if strings.Count(put, `"RepositoryRole"`) != 1 {
			t.Errorf("%s: admin role listed twice: %s", admin, put)
		}
	}
}

// When the read-back after the change fails, Mergepace can't tell what
// GitHub kept: it puts the old list back, so a retry starts from there and
// never finds a wider bypass "already there".
func TestAllowAdminBypassReadBackFails(t *testing.T) {
	f := &bypassFake{list: ownList, failGet: 2,
		ruleset: `{"name":"M","rules":[],"bypass_actors":[]}`,
		stored:  `{"name":"M","rules":[],"bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`}
	_, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M")
	if err == nil || errors.Is(err, ErrBypassStuck) {
		t.Fatalf("err %v", err)
	}
	if len(f.puts) != 2 || !strings.Contains(f.puts[1], `"bypass_actors":[]`) {
		t.Errorf("old list not put back: %v", f.puts)
	}
	if f.ruleset != `{"bypass_actors":[],"name":"M","rules":[]}` {
		t.Errorf("left as %s", f.ruleset)
	}
	// Putting it back fails too: said, so a person removes it.
	f = &bypassFake{list: ownList, failGet: 2, failPut: 2,
		ruleset: `{"name":"M","rules":[],"bypass_actors":[]}`}
	if _, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); !errors.Is(err, ErrBypassStuck) {
		t.Errorf("stuck: %v", err)
	}
}

// When GitHub doesn't keep pull_request mode, the old list goes back and
// ErrBypassMode says nothing was changed: the bypass never covers pushes.
func TestAllowAdminBypassFailsClosed(t *testing.T) {
	f := &bypassFake{list: ownList,
		ruleset: `{"name":"M","rules":[],"bypass_actors":[]}`,
		stored:  `{"name":"M","rules":[],"bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`}
	_, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M")
	if !errors.Is(err, ErrBypassMode) {
		t.Fatalf("err %v", err)
	}
	if len(f.puts) != 2 || !strings.Contains(f.puts[1], `"bypass_actors":[]`) {
		t.Errorf("old list not put back: %v", f.puts)
	}
	if errors.Is(err, ErrBypassStuck) {
		t.Error("put back, yet said stuck")
	}
	// Putting it back fails too: said, so a person removes it.
	f = &bypassFake{list: ownList, failPut: 2,
		ruleset: `{"name":"M","rules":[],"bypass_actors":[]}`,
		stored:  `{"name":"M","rules":[],"bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`}
	if _, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); !errors.Is(err, ErrBypassMode) || !errors.Is(err, ErrBypassStuck) {
		t.Errorf("stuck: %v", err)
	}
}

// No ruleset of its own: Mergepace never writes to one from the
// organization. A hidden bypass list is never overwritten.
func TestAllowAdminBypassRefuses(t *testing.T) {
	f := &bypassFake{list: `[{"id":6,"name":"M","source_type":"Organization"}]`}
	if _, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); !errors.Is(err, ErrNoOwnRuleset) {
		t.Errorf("no own ruleset: %v", err)
	}
	for _, rs := range []string{`{"name":"M","rules":[]}`, `{"name":"M","rules":[],"bypass_actors":null}`} {
		f = &bypassFake{list: ownList, ruleset: rs}
		var refused *RulesetRefusedError
		if _, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); !errors.As(err, &refused) || len(f.puts) != 0 {
			t.Errorf("hidden list %s: %v, puts %v", rs, err, f.puts)
		}
	}
}

// A change that fails in a way GitHub may still have applied is read back:
// kept as asked, it's done; kept wider, the old list goes back; not
// applied, the error says so and nothing more is written.
func TestAllowAdminBypassPutErrorReadBack(t *testing.T) {
	const empty = `{"name":"M","rules":[],"bypass_actors":[]}`
	const always = `{"name":"M","rules":[],"bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`
	f := &bypassFake{list: ownList, failPut: 1, applied: true, ruleset: empty}
	if added, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); err != nil || !added || len(f.puts) != 1 || f.gets != 2 {
		t.Errorf("applied as asked: added %v, err %v, puts %v, gets %d", added, err, f.puts, f.gets)
	}
	f = &bypassFake{list: ownList, failPut: 1, applied: true, ruleset: empty, stored: always}
	_, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M")
	if !errors.Is(err, ErrBypassMode) || errors.Is(err, ErrBypassStuck) || len(f.puts) != 2 || !strings.Contains(f.puts[1], `"bypass_actors":[]`) {
		t.Errorf("applied wider: err %v, puts %v", err, f.puts)
	}
	f = &bypassFake{list: ownList, failPut: 1, ruleset: empty}
	_, err = f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M")
	if err == nil || errors.Is(err, ErrBypassMode) || errors.Is(err, ErrBypassStuck) || len(f.puts) != 1 || f.gets != 2 {
		t.Errorf("not applied: err %v, puts %v, gets %d", err, f.puts, f.gets)
	}
}

// A change that fails with a server error, then a read-back that fails
// too: what GitHub kept is unknown, so the old list goes back and the
// change's own error is returned (not stuck: the put back worked).
func TestAllowAdminBypassPutAndReadBackFail(t *testing.T) {
	const empty = `{"name":"M","rules":[],"bypass_actors":[]}`
	for _, applied := range []bool{true, false} {
		f := &bypassFake{list: ownList, failPut: 1, failGet: 2, applied: applied, ruleset: empty}
		_, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M")
		var ge *Error
		if !errors.As(err, &ge) || ge.Status != http.StatusInternalServerError || errors.Is(err, ErrBypassStuck) || errors.Is(err, ErrBypassMode) {
			t.Errorf("applied %v: err %v, want the change's server error", applied, err)
		}
		if len(f.puts) != 2 || !strings.Contains(f.puts[1], `"bypass_actors":[]`) {
			t.Errorf("applied %v: old list not put back: %v", applied, f.puts)
		}
		if f.ruleset != `{"bypass_actors":[],"name":"M","rules":[]}` {
			t.Errorf("applied %v: left as %s", applied, f.ruleset)
		}
	}
}

// A request cut short after the change still reads the ruleset back and
// puts the old list back, on a context of its own.
func TestAllowAdminBypassUndoOutlivesRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &bypassFake{list: ownList,
		ruleset: `{"name":"M","rules":[],"bypass_actors":[]}`,
		stored:  `{"name":"M","rules":[],"bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`,
		onPut: func(n int) {
			if n == 1 {
				cancel()
			}
		}}
	_, err := f.server(t).AllowAdminBypass(ctx, "a", "b", "M")
	if !errors.Is(err, ErrBypassMode) || errors.Is(err, ErrBypassStuck) {
		t.Fatalf("err %v", err)
	}
	if len(f.puts) != 2 || f.ruleset != `{"bypass_actors":[],"name":"M","rules":[]}` {
		t.Errorf("old list not put back: puts %v, left as %s", f.puts, f.ruleset)
	}
}

// When admins could already bypass the ruleset for direct pushes and
// GitHub won't narrow it, the old list goes back and the error says they
// still can.
func TestAllowAdminBypassWasWide(t *testing.T) {
	const always = `{"name":"M","rules":[],"bypass_actors":[{"actor_id":5,"actor_type":"RepositoryRole","bypass_mode":"always"}]}`
	f := &bypassFake{list: ownList, ruleset: always, stored: always}
	_, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M")
	if !errors.Is(err, ErrBypassMode) || !errors.Is(err, ErrBypassWasWide) || errors.Is(err, ErrBypassStuck) {
		t.Fatalf("err %v", err)
	}
	f = &bypassFake{list: ownList, ruleset: `{"name":"M","rules":[],"bypass_actors":[]}`, stored: always}
	if _, err := f.server(t).AllowAdminBypass(context.Background(), "a", "b", "M"); errors.Is(err, ErrBypassWasWide) {
		t.Errorf("none before, yet said wide: %v", err)
	}
}
