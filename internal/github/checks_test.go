package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// A ruleset holding only Mergepace's check is widened to the default
// branch; one holding other rules keeps its targets.
func TestFixRulesetTargets(t *testing.T) {
	for name, c := range map[string]struct {
		rules  string
		widens bool
	}{
		"only ours":  {`[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"M"}]}}]`, true},
		"others too": {`[{"type":"pull_request"},{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"M"}]}}]`, false},
	} {
		var put string
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/repos/a/b/rulesets" && r.Method == http.MethodGet:
				io.WriteString(w, `[{"id":5,"name":"M","source_type":"Repository"}]`)
			case r.URL.Path == "/repos/a/b/rulesets/5" && r.Method == http.MethodGet:
				io.WriteString(w, `{"name":"M","target":"branch","conditions":{"ref_name":{"include":["refs/heads/rel"],"exclude":["~DEFAULT_BRANCH"]}},"rules":`+c.rules+`}`)
			case r.URL.Path == "/repos/a/b/rulesets/5" && r.Method == http.MethodPut:
				b, _ := io.ReadAll(r.Body)
				put = string(b)
				io.WriteString(w, `{}`)
			default:
				http.NotFound(w, r)
			}
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		if err := cl.RequireCheck(context.Background(), "a", "b", "M", 9); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		srv.Close()
		widened := strings.Contains(put, `"~DEFAULT_BRANCH"]`) && strings.Contains(put, `"exclude":[]`)
		if widened != c.widens || !strings.Contains(put, `"integration_id":9`) || !strings.Contains(put, `"enforcement":"active"`) {
			t.Errorf("%s: widened=%v: %s", name, widened, put)
		}
	}
}

// PutCheckRun says what the run it updated showed before, and nothing when
// it made a new one.
func TestPutCheckRunReturnsOldVerdict(t *testing.T) {
	for name, c := range map[string]struct {
		found      string
		method     string
		status     string
		conclusion string
	}{
		"patched, waiting": {`{"check_runs":[{"id":7,"status":"in_progress","conclusion":null,"app":{"id":9}}]}`, http.MethodPatch, "in_progress", ""},
		"patched, done":    {`{"check_runs":[{"id":7,"status":"completed","conclusion":"failure","app":{"id":9}}]}`, http.MethodPatch, "completed", "failure"},
		"other app's run":  {`{"check_runs":[{"id":8,"status":"completed","conclusion":"success","app":{"id":3}}]}`, http.MethodPost, "", ""},
		"created":          {`{"check_runs":[]}`, http.MethodPost, "", ""},
	} {
		var wrote string
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/repos/a/b/commits/abc/check-runs" && r.Method == http.MethodGet:
				io.WriteString(w, c.found)
			case r.URL.Path == "/repos/a/b/check-runs/7" && r.Method == http.MethodPatch,
				r.URL.Path == "/repos/a/b/check-runs" && r.Method == http.MethodPost:
				wrote = r.Method
				io.WriteString(w, `{"id":7}`)
			default:
				http.NotFound(w, r)
			}
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		status, conclusion, err := cl.PutCheckRun(context.Background(), "a", "b", 9, CheckRun{Name: "M", HeadSHA: "abc", Status: "completed", Conclusion: "success"})
		srv.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if wrote != c.method || status != c.status || conclusion != c.conclusion {
			t.Errorf("%s: wrote %q, old %q/%q; want %q, %q/%q", name, wrote, status, conclusion, c.method, c.status, c.conclusion)
		}
	}
}

// A refused update returns no old verdict, only the error.
func TestPutCheckRunRefused(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			io.WriteString(w, `{"check_runs":[{"id":7,"status":"in_progress","app":{"id":9}}]}`)
			return
		}
		http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	status, conclusion, err := cl.PutCheckRun(context.Background(), "a", "b", 9, CheckRun{Name: "M", HeadSHA: "abc", Status: "in_progress"})
	if err == nil || status != "" || conclusion != "" {
		t.Fatalf("got %q/%q, %v", status, conclusion, err)
	}
}

// unrequireFake serves a repository's rulesets and records every write.
type unrequireFake struct {
	list   string            // GET /rulesets
	later  string            // GET /rulesets from the second read on, when set
	sets   map[string]string // ruleset ID → GET /rulesets/{id}
	refuse map[string]int    // "METHOD path" → status to refuse with
	writes []string          // "METHOD path body"
	reads  []string          // paths read
	lists  int               // GET /rulesets count
}

func (f *unrequireFake) serve(t *testing.T) *Client {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code, ok := f.refuse[r.Method+" "+r.URL.Path]; ok {
			http.Error(w, `{"message":"Resource not accessible by integration"}`, code)
			return
		}
		if r.Method != http.MethodGet {
			b, _ := io.ReadAll(r.Body)
			f.writes = append(f.writes, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(b)))
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			io.WriteString(w, `{}`)
			return
		}
		f.reads = append(f.reads, r.URL.Path)
		if r.URL.Path == "/repos/a/b/rulesets" {
			f.lists++
			if f.lists > 1 && f.later != "" {
				io.WriteString(w, f.later)
				return
			}
			io.WriteString(w, f.list)
			return
		}
		if body, ok := f.sets[strings.TrimPrefix(r.URL.Path, "/repos/a/b/rulesets/")]; ok {
			io.WriteString(w, body)
			return
		}
		http.NotFound(w, r)
	}))
	return &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
}

const ourRule = `{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":false,"required_status_checks":[{"context":"M","integration_id":9}]}}`

func TestUnrequireCheck(t *testing.T) {
	for name, c := range map[string]struct {
		list   string
		set    string // ruleset 5
		writes []string
	}{
		"no ruleset": {
			list: `[{"id":3,"name":"Other","source_type":"Repository"}]`,
		},
		"only ours": {
			list:   `[{"id":3,"name":"Other","source_type":"Repository"},{"id":5,"name":"M","source_type":"Repository"}]`,
			set:    `{"id":5,"name":"M","target":"branch","enforcement":"active","rules":[` + ourRule + `]}`,
			writes: []string{"DELETE /repos/a/b/rulesets/5"},
		},
		"only ours, from any source": {
			list:   `[{"id":5,"name":"M","source_type":"Repository"}]`,
			set:    `{"id":5,"name":"M","rules":[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"M"}]}}]}`,
			writes: []string{"DELETE /repos/a/b/rulesets/5"},
		},
		"ours plus another rule": {
			list: `[{"id":5,"name":"M","source_type":"Repository"}]`,
			set: `{"id":5,"name":"M","target":"branch","enforcement":"evaluate","conditions":{"ref_name":{"include":["refs/heads/rel"],"exclude":[]}},` +
				`"bypass_actors":[{"actor_id":1,"actor_type":"RepositoryRole","bypass_mode":"always"}],"rules":[{"type":"pull_request"},` + ourRule + `]}`,
			writes: []string{`PUT /repos/a/b/rulesets/5 {"bypass_actors":[{"actor_id":1,"actor_type":"RepositoryRole","bypass_mode":"always"}],` +
				`"conditions":{"ref_name":{"exclude":[],"include":["refs/heads/rel"]}},"enforcement":"evaluate","name":"M","rules":[{"type":"pull_request"}],"target":"branch"}`},
		},
		"ours plus another check": {
			list: `[{"id":5,"name":"M","source_type":"Repository"}]`,
			set:  `{"id":5,"name":"M","target":"branch","enforcement":"active","rules":[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"ci","integration_id":15},{"context":"M","integration_id":9}]}}]}`,
			writes: []string{`PUT /repos/a/b/rulesets/5 {"enforcement":"active","name":"M",` +
				`"rules":[{"parameters":{"required_status_checks":[{"context":"ci","integration_id":15}]},"type":"required_status_checks"}],"target":"branch"}`},
		},
		"our name from another app": {
			list: `[{"id":5,"name":"M","source_type":"Repository"}]`,
			set:  `{"id":5,"name":"M","rules":[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"M","integration_id":15}]}}]}`,
		},
		"organization ruleset": {
			list: `[{"id":7,"name":"M","source_type":"Organization"}]`,
		},
		"enterprise ruleset": {
			list: `[{"id":7,"name":"M","source_type":"Enterprise"}]`,
		},
		"enterprise ruleset first, then ours": {
			list:   `[{"id":7,"name":"M","source_type":"Enterprise"},{"id":5,"name":"M","source_type":"Repository"}]`,
			set:    `{"id":5,"name":"M","rules":[` + ourRule + `]}`,
			writes: []string{"DELETE /repos/a/b/rulesets/5"},
		},
		"trimmed rule keeps its other parameters": {
			list: `[{"id":5,"name":"M","source_type":"Repository"}]`,
			set: `{"id":5,"name":"M","target":"branch","enforcement":"active","rules":[{"type":"required_status_checks","parameters":{` +
				`"strict_required_status_checks_policy":true,"do_not_enforce_on_create":true,"required_status_checks":[{"context":"ci","integration_id":15},{"context":"M","integration_id":9}]}}]}`,
			writes: []string{`PUT /repos/a/b/rulesets/5 {"enforcement":"active","name":"M","rules":[{"parameters":{"do_not_enforce_on_create":true,` +
				`"required_status_checks":[{"context":"ci","integration_id":15}],"strict_required_status_checks_policy":true},"type":"required_status_checks"}],"target":"branch"}`},
		},
		"two check rules, ours and another app's": {
			list: `[{"id":5,"name":"M","source_type":"Repository"}]`,
			set: `{"id":5,"name":"M","target":"branch","enforcement":"active","rules":[` + ourRule +
				`,{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"ci","integration_id":15}]}}]}`,
			writes: []string{`PUT /repos/a/b/rulesets/5 {"enforcement":"active","name":"M",` +
				`"rules":[{"parameters":{"required_status_checks":[{"context":"ci","integration_id":15}]},"type":"required_status_checks"}],"target":"branch"}`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := &unrequireFake{list: c.list, sets: map[string]string{"5": c.set, "7": `{"id":7,"name":"M","rules":[` + ourRule + `]}`}}
			if err := f.serve(t).UnrequireCheck(context.Background(), "a", "b", "M", 9); err != nil {
				t.Fatal(err)
			}
			if strings.Join(f.writes, "\n") != strings.Join(c.writes, "\n") {
				t.Errorf("writes:\n%s\nwant:\n%s", strings.Join(f.writes, "\n"), strings.Join(c.writes, "\n"))
			}
			for _, p := range f.reads {
				if p == "/repos/a/b/rulesets/7" {
					t.Error("read the organization's ruleset")
				}
			}
		})
	}
}

// A refusal says what a person can do instead: delete the ruleset only when
// it holds nothing but Mergepace's check, otherwise remove only the check. A
// plan refusal stays ErrPlan.
func TestUnrequireCheckRefused(t *testing.T) {
	const (
		whole = `Mergepace may not change rulesets here (it needs Administration: read and write). Delete the "M" ruleset on GitHub: Settings → Rules → Rulesets.`
		check = `Mergepace may not change rulesets here (it needs Administration: read and write). On GitHub, open Settings → Rules → Rulesets → "M" and remove only the "M" check.`
	)
	only := `{"id":5,"name":"M","rules":[` + ourRule + `]}`
	shared := `{"id":5,"name":"M","rules":[{"type":"pull_request"},` + ourRule + `]}`
	for name, c := range map[string]struct {
		set    string
		refuse map[string]int
		want   string
	}{
		"list 403":        {only, map[string]int{"GET /repos/a/b/rulesets": http.StatusForbidden}, check},
		"list 404":        {only, map[string]int{"GET /repos/a/b/rulesets": http.StatusNotFound}, check},
		"read 403":        {only, map[string]int{"GET /repos/a/b/rulesets/5": http.StatusForbidden}, check},
		"read 404":        {only, map[string]int{"GET /repos/a/b/rulesets/5": http.StatusNotFound}, check},
		"delete 403":      {only, map[string]int{"DELETE /repos/a/b/rulesets/5": http.StatusForbidden}, whole},
		"put 403":         {shared, map[string]int{"PUT /repos/a/b/rulesets/5": http.StatusForbidden}, check},
		"put 404, listed": {shared, map[string]int{"PUT /repos/a/b/rulesets/5": http.StatusNotFound}, check},
	} {
		t.Run(name, func(t *testing.T) {
			f := &unrequireFake{list: `[{"id":5,"name":"M","source_type":"Repository"}]`, sets: map[string]string{"5": c.set}, refuse: c.refuse}
			err := f.serve(t).UnrequireCheck(context.Background(), "a", "b", "M", 9)
			var re *RulesetRefusedError
			if !errors.As(err, &re) {
				t.Fatalf("got %v, want a RulesetRefusedError", err)
			}
			if err.Error() != c.want {
				t.Errorf("message:\n%s\nwant:\n%s", err, c.want)
			}
			var ge *Error
			if !errors.As(err, &ge) {
				t.Error("GitHub's answer isn't kept")
			}
		})
	}
	t.Run("plan", func(t *testing.T) {
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`, http.StatusForbidden)
		}))
		defer srv.Close()
		err := (&Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}).UnrequireCheck(context.Background(), "a", "b", "M", 9)
		if !errors.Is(err, ErrPlan) {
			t.Fatalf("got %v, want ErrPlan", err)
		}
	})
}

// A DELETE carries no body.
func TestSendWithoutBody(t *testing.T) {
	var body, ctype string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body, ctype = string(b), r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := (&Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}).send(context.Background(), http.MethodDelete, "/x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if body != "" || ctype != "" {
		t.Errorf("body %q, content type %q; want none", body, ctype)
	}
}

// A ruleset deleted between the list and the read or write is already not
// required: nil, with no other write.
func TestUnrequireCheckRulesetGone(t *testing.T) {
	only := `{"id":5,"name":"M","rules":[` + ourRule + `]}`
	for name, refuse := range map[string]map[string]int{
		"read 404":   {"GET /repos/a/b/rulesets/5": http.StatusNotFound},
		"delete 404": {"DELETE /repos/a/b/rulesets/5": http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			f := &unrequireFake{list: `[{"id":5,"name":"M","source_type":"Repository"}]`, later: `[]`,
				sets: map[string]string{"5": only}, refuse: refuse}
			if err := f.serve(t).UnrequireCheck(context.Background(), "a", "b", "M", 9); err != nil {
				t.Fatalf("got %v, want nil", err)
			}
			if len(f.writes) != 0 || f.lists != 2 {
				t.Errorf("writes %v, lists %d; want none and 2", f.writes, f.lists)
			}
		})
	}
}

// #1502: when the rules go past requiredRulePages full pages, a page read
// that already shows the check as Required (tied to our app) answers
// Required at once; one that shows it only unpinned or from another app
// still can't tell (errRequiredUnknown), as a rule not read may tie it.
func TestCheckRequiredFullPagesRequiredSeen(t *testing.T) {
	for name, c := range map[string]struct {
		id    int64
		want  string
		pages int
	}{
		"ours":      {42, Required, 1},
		"other app": {7, "", requiredRulePages},
		"unpinned":  {0, "", requiredRulePages},
	} {
		pages, protRead := 0, false
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/o/r/rules/branches/main":
				pages++
				rules := make([]string, 100)
				for i := range rules {
					rules[i] = `{"type":"pull_request"}`
				}
				if r.URL.Query().Get("page") == "1" {
					rules[0] = fmt.Sprintf(`{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"mergepace","integration_id":%d}]}}`, c.id)
				}
				io.WriteString(w, "["+strings.Join(rules, ",")+"]")
			case "/repos/o/r/branches/main/protection/required_status_checks":
				protRead = true
				http.Error(w, `{"message":"Branch not protected"}`, http.StatusNotFound)
			default:
				http.NotFound(w, r)
			}
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		got, err := cl.CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42)
		srv.Close()
		if c.want == Required {
			if err != nil || got != Required {
				t.Errorf("%s: CheckRequired = %q, %v; want %q", name, got, err, Required)
			}
		} else if !errors.Is(err, errRequiredUnknown) {
			t.Errorf("%s: CheckRequired = %q, %v; want errRequiredUnknown", name, got, err)
		}
		if pages != c.pages {
			t.Errorf("%s: read %d pages of rules, want %d", name, pages, c.pages)
		}
		if protRead {
			t.Errorf("%s: read the branch protection, want it left alone", name)
		}
	}
}

// #1524 item 1: send builds its request in newRequest: GitHub's headers
// and the token, and a request that can't be made is a *RequestError.
func TestSendUsesNewRequest(t *testing.T) {
	var h http.Header
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Token: "tok"}
	if err := c.send(context.Background(), http.MethodPost, "/x", map[string]string{"a": "b"}, nil); err != nil {
		t.Fatal(err)
	}
	if h.Get("Authorization") != "Bearer tok" || h.Get("X-GitHub-Api-Version") != "2022-11-28" ||
		h.Get("User-Agent") != "mergepace" || h.Get("Content-Type") != "application/json" {
		t.Errorf("headers %v", h)
	}
	bad := &Client{BaseURL: "://bad", HTTP: githubtest.HTTP(srv)}
	var re *RequestError
	if err := bad.send(context.Background(), http.MethodPost, "/x", nil, nil); !errors.As(err, &re) {
		t.Fatalf("got %v, want a *RequestError", err)
	}
}

// #1755 item 7: CheckRequired counts classic protection as
// requiredCheckApps does: each of checks with its app, and a name only in
// contexts from any source, also when checks lists others (it used to
// read contexts only when checks was empty, missing that requirement).
// Since #2233 it reads them from the branch's protection summary alone.
func TestCheckRequiredProtectionAsRequiredCheckApps(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, checks, want string
	}{
		{"from the app", `"contexts":["mergepace"],"checks":[{"context":"mergepace","app_id":42}]`, Required},
		{"from another app", `"contexts":["mergepace"],"checks":[{"context":"mergepace","app_id":7}]`, OtherApp},
		{"by name, no checks listed", `"contexts":["mergepace"],"checks":[]`, Unpinned},
		{"by name only, other checks listed", `"contexts":["mergepace","test"],"checks":[{"context":"test","app_id":15368}]`, Unpinned},
		{"any source (-1)", `"contexts":["mergepace"],"checks":[{"context":"mergepace","app_id":-1}]`, Unpinned},
		{"other checks", `"contexts":["test"],"checks":[{"context":"test","app_id":15368}]`, NotRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The protection settings are never read: they fail if asked.
			h := &requiredHost{branch: protectedMain(tc.checks)}
			got, err := h.client(t).CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42)
			if err != nil || got != tc.want {
				t.Fatalf("CheckRequired = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	// A plan without rulesets is still ErrPlan, as before.
	h := &requiredHost{rulesStatus: http.StatusForbidden, rulesBody: `{"message":"Upgrade to GitHub Pro or make this repository public to enable this feature."}`}
	if _, err := h.client(t).CheckRequired(context.Background(), "o", "r", "main", "mergepace", 42); !errors.Is(err, ErrPlan) {
		t.Fatalf("plan: err %v, want ErrPlan", err)
	}
}

// CreateCheckRun is one write: a new run on the head, nothing read first.
func TestCreateCheckRunOneWrite(t *testing.T) {
	t.Parallel()
	var calls []string
	var got CheckRun
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodPost && r.URL.Path == "/repos/a/b/check-runs" {
			json.NewDecoder(r.Body).Decode(&got)
			io.WriteString(w, `{"id":8}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	if err := cl.CreateCheckRun(context.Background(), "a", "b", CheckRun{Name: "M", HeadSHA: "abc", Status: "in_progress"}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != "POST /repos/a/b/check-runs" || got.HeadSHA != "abc" || got.Status != "in_progress" {
		t.Errorf("calls %v, posted %+v; want one POST of the run", calls, got)
	}
}
