package azuredevops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

const (
	personToken = "ado-person-token-5b2a"
	projA       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	projB       = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	projBad     = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	projDenied  = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	projGone    = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	projBoom    = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	projHTML    = "99999999-9999-4999-8999-999999999999"
	projOther   = "88888888-8888-4888-8888-888888888888"
)

// connectFake answers the connect reads with the person's token only (the
// organization's ID is read with the connection's). mode picks the project
// list's behaviour.
func connectFake(t *testing.T, mode string) (*Adapter, *httptest.Server) {
	t.Helper()
	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		p := r.URL.EscapedPath()
		if p == "/acme/_apis/connectionData" {
			if auth != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			write(w, map[string]any{"instanceId": orgID})
			return
		}
		if auth != "Bearer "+personToken || r.URL.Query().Get("api-version") != "7.0" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		q := r.URL.Query()
		switch {
		case p == "/acme/_apis/projects":
			if q.Get("stateFilter") != "wellFormed" || q.Get("$top") != "100" {
				t.Errorf("projects read with %s", r.URL.RawQuery)
			}
			switch mode {
			case "odd":
				write(w, map[string]any{"value": []any{map[string]any{"id": "nope", "name": "x"}}})
			case "html":
				w.WriteHeader(http.StatusNonAuthoritativeInfo)
				_, _ = w.Write([]byte("<html>" + personToken))
			case "notjson":
				_, _ = w.Write([]byte("<html>" + personToken))
			case "many": // 100 projects a page, a new token every time
				items := make([]any, 0, 100)
				for i := range 100 {
					items = append(items, map[string]any{"id": fmt.Sprintf("00000000-0000-4000-8000-%012d", i), "name": "p"})
				}
				w.Header().Set(continuationHeader, q.Get("continuationToken")+"n")
				write(w, map[string]any{"value": items})
			case "loop": // the same token every time
				w.Header().Set(continuationHeader, "again")
				write(w, map[string]any{"value": []any{map[string]any{"id": projA, "name": "Web App"}}})
			default:
				if q.Get("continuationToken") == "next-1" {
					write(w, map[string]any{"count": 1, "value": []any{
						map[string]any{"id": strings.ToUpper(projB), "name": "Site"}}})
					return
				}
				w.Header().Set(continuationHeader, "next-1")
				write(w, map[string]any{"count": 1, "value": []any{
					map[string]any{"id": projA, "name": "Web App"}}})
			}
		case p == "/acme/"+projA+"/_apis/git/repositories", p == "/acme/"+projB+"/_apis/git/repositories":
			id := projA
			if strings.Contains(p, projB) {
				id = projB
			}
			write(w, map[string]any{"count": 3, "value": []any{
				map[string]any{"id": repoID, "name": "api", "defaultBranch": "refs/heads/main",
					"webUrl":  "https://" + r.Host + "/acme/Web%20App/_git/api",
					"project": map[string]any{"id": id, "name": "Web App", "visibility": "private"}},
				map[string]any{"id": disabledID, "name": "old", "isDisabled": true,
					"project": map[string]any{"id": id, "name": "Web App", "visibility": "private"}},
				map[string]any{"id": siteID, "name": "site", "defaultBranch": "refs/heads/trunk", "webUrl": "https://elsewhere.example/site",
					"project": map[string]any{"id": id, "name": "Web App", "visibility": "organization"}},
			}})
		case p == "/acme/"+projBad+"/_apis/git/repositories":
			write(w, map[string]any{"value": []any{map[string]any{"id": repoID, "name": "x",
				"project": map[string]any{"id": projB, "name": "Other"}}}})
		case p == "/acme/"+projDenied+"/_apis/git/repositories":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"no ` + personToken + `"}`))
		case p == "/acme/"+projGone+"/_apis/git/repositories":
			w.WriteHeader(http.StatusNotFound)
		case p == "/acme/"+projBoom+"/_apis/git/repositories":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom ` + personToken + `"}`))
		case p == "/acme/"+projHTML+"/_apis/git/repositories":
			w.WriteHeader(http.StatusNonAuthoritativeInfo)
			_, _ = w.Write([]byte("<html>" + personToken))
		case p == "/acme/"+projOther+"/_apis/git/repositories":
			write(w, map[string]any{"count": 0})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return newAdapter(t, srv), srv
}

func noSecret(t *testing.T, what string, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("%s: no error", what)
		return
	}
	for _, s := range []string{personToken, token} {
		if strings.Contains(err.Error(), s) || strings.Contains(fmt.Sprintf("%+v", err), s) {
			t.Errorf("%s: the error holds a token: %v", what, err)
		}
	}
}

func TestConnectableProjectsThroughPages(t *testing.T) {
	t.Parallel()
	a, _ := connectFake(t, "")
	got, err := a.ConnectableProjects(context.Background(), personToken)
	if err != nil {
		t.Fatal(err)
	}
	want := []Project{{ID: projA, Name: "Web App"}, {ID: projB, Name: "Site"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("ConnectableProjects = %+v; want %+v", got, want)
	}
}

func TestConnectableProjectsFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, _ := connectFake(t, "")
	for name, tok := range map[string]string{"empty": "", "spaced": "a b", "wrong": "other-token"} {
		_, err := a.ConnectableProjects(ctx, tok)
		noSecret(t, name, err)
		if tok != "other-token" && err != nil && !strings.Contains(err.Error(), "sign in") {
			t.Errorf("%s: %q doesn't say what to do", name, err)
		}
	}
	if _, err := a.ConnectableProjects(ctx, "other-token"); !errors.Is(err, errConnectDenied) {
		t.Errorf("a refused token = %v; want errConnectDenied", err)
	}
	for _, mode := range []string{"odd", "html", "notjson", "many", "loop"} {
		a, _ := connectFake(t, mode)
		got, err := a.ConnectableProjects(ctx, personToken)
		noSecret(t, mode, err)
		if got != nil {
			t.Errorf("%s: gave a list with the error: %v", mode, got)
		}
	}
}

func TestConnectableProjectsOverTheCapIsReported(t *testing.T) {
	t.Parallel()
	a, _ := connectFake(t, "many")
	a.http.MaxItems = 150
	_, err := a.ConnectableProjects(context.Background(), personToken)
	if !errors.Is(err, errConnectTooMany) {
		t.Errorf("a list over the cap = %v; want errConnectTooMany", err)
	}
}

func TestProjectReposMapsLikeRepo(t *testing.T) {
	t.Parallel()
	a, _ := connectFake(t, "")
	got, err := a.ProjectRepos(context.Background(), personToken, strings.ToUpper(projA))
	if err != nil {
		t.Fatal(err)
	}
	want := []codehost.Repo{
		{ID: repoID, OwnerID: orgID, Path: "acme/Web App/api", DefaultBranch: "main", Visibility: codehost.Private,
			WebURL: got[0].WebURL},
		{ID: siteID, OwnerID: orgID, Path: "acme/Web App/site", DefaultBranch: "trunk", Visibility: codehost.Public,
			WebURL: a.base + "/Web%20App/_git/site"},
	}
	if len(got) != len(want) {
		t.Fatalf("ProjectRepos = %+v; want %d repositories (the disabled one left out)", got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("repo %d = %+v; want %+v", i, got[i], want[i])
		}
	}
	if !strings.HasPrefix(got[0].WebURL, a.base+"/") {
		t.Errorf("web URL %q isn't on the organization", got[0].WebURL)
	}
}

func TestProjectReposFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, _ := connectFake(t, "")
	for name, c := range map[string]struct {
		tok, project string
		want         error
	}{
		"no token":        {"", projA, errConnectNoToken},
		"spaced token":    {"a b", projA, errConnectDenied},
		"not an ID":       {personToken, "../x", errConnectGone},
		"another project": {personToken, projBad, errConnectOdd},
		"forbidden":       {personToken, projDenied, errConnectDenied},
		"not found":       {personToken, projGone, errConnectGone},
		"sign-in page":    {personToken, projHTML, errConnectDenied},
		"no list":         {personToken, projOther, errConnectOdd},
		"refused":         {"other-token", projA, errConnectDenied},
		"server error":    {personToken, projBoom, nil},
	} {
		got, err := a.ProjectRepos(ctx, c.tok, c.project)
		noSecret(t, name, err)
		if c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s: error = %v; want %v", name, err, c.want)
		}
		if got != nil {
			t.Errorf("%s: gave a list with the error", name)
		}
	}
	if _, err := a.ProjectRepos(ctx, personToken, projGone); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("a project that isn't there = %v; want codehost.ErrNotFound", err)
	}
}

func TestProjectReposOverTheCapIsReported(t *testing.T) {
	t.Parallel()
	a, _ := connectFake(t, "")
	a.http.MaxItems = 1
	_, err := a.ProjectRepos(context.Background(), personToken, projA)
	if !errors.Is(err, errConnectTooMany) {
		t.Errorf("a list over the cap = %v; want errConnectTooMany", err)
	}
}
