package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.CheckReporter = (*Adapter)(nil)

func known(t *testing.T, a *Adapter) {
	t.Helper()
	if _, err := a.Repo(context.Background(), "acme/app"); err != nil {
		t.Fatal(err)
	}
}

func TestReportCheckStates(t *testing.T) {
	t.Parallel()
	if !(&Adapter{}).Caps().Has(codehost.CapCheck) {
		t.Error("Caps lacks CapCheck")
	}
	for _, tc := range []struct {
		in   codehost.CheckState
		want string
	}{
		{codehost.CheckPending, "INPROGRESS"},
		{codehost.CheckPass, "SUCCESSFUL"},
		{codehost.CheckFail, "FAILED"},
		{"weird", "FAILED"},
		{"", "FAILED"},
	} {
		f := &fake{}
		a, logs := setup(t, f)
		known(t, a)
		long := strings.Repeat("word ", 100)
		err := a.ReportCheck(context.Background(), repoUUID, full7, codehost.Check{State: tc.in, Title: "Waiting", Summary: long, URL: "https://mp.example/acme/app"})
		noSecret(t, logs, err)
		if err != nil {
			t.Fatalf("%q: %v", tc.in, err)
		}
		if len(f.posts) != 1 {
			t.Fatalf("%q: posts = %v", tc.in, f.posts)
		}
		method, rest, _ := strings.Cut(f.posts[0], " ")
		_, body, _ := strings.Cut(rest, " ")
		var got statusJSON
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatal(err)
		}
		if method != http.MethodPost || got.Key != "mergepace" || got.State != tc.want || got.URL != "https://mp.example/acme/app" || got.Name == "" {
			t.Errorf("%q: sent %s %+v, want state %s", tc.in, method, got, tc.want)
		}
		if n := len([]rune(got.Description)); n == 0 || n > 255 || !strings.HasPrefix(got.Description, "Waiting word") {
			t.Errorf("description %d runes: %q", n, got.Description)
		}
		if f.auth[len(f.auth)-1] != "Bearer "+token {
			t.Error("the token wasn't sent")
		}
	}
}

func TestReportCheckEmptyURLSendsNothing(t *testing.T) {
	t.Parallel()
	f := &fake{}
	a, _ := setup(t, f)
	known(t, a)
	n := f.callCount()
	if err := a.ReportCheck(context.Background(), repoUUID, full7, codehost.Check{State: codehost.CheckPass, Title: "ok"}); err == nil {
		t.Fatal("an empty URL was accepted")
	}
	if f.callCount() != n {
		t.Error("a call was made for a check without a link")
	}
}

func TestReportCheckRefusals(t *testing.T) {
	t.Parallel()
	path := "/2.0/repositories/" + wsUUID + "/" + repoUUID + "/commit/" + full7 + "/statuses/build"
	for _, st := range []int{401, 403, 404} {
		f := &fake{status: map[string]int{path: st}}
		a, logs := setup(t, f)
		known(t, a)
		err := a.ReportCheck(context.Background(), repoUUID, full7, codehost.Check{State: codehost.CheckPass, URL: "https://mp.example/x"})
		noSecret(t, logs, err)
		if err == nil || !strings.Contains(err.Error(), "repository:write") {
			t.Errorf("%d: error %v should say what to do next", st, err)
		}
	}
}

func TestReportCheckUnknownRepoOrCommit(t *testing.T) {
	t.Parallel()
	f := &fake{}
	a, _ := setup(t, f)
	c := codehost.Check{State: codehost.CheckPass, URL: "https://mp.example/x"}
	if err := a.ReportCheck(context.Background(), repoUUID, full7, c); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("unread repository: %v", err)
	}
	known(t, a)
	if err := a.ReportCheck(context.Background(), repoUUID, "../x", c); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("bad commit: %v", err)
	}
	if len(f.posts) != 0 {
		t.Error("posted for a bad request")
	}
}
