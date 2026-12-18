package bitbucket

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

const (
	otherWS = "{33333333-3333-3333-3333-333333333333}"
	userTok = "person-token-9d41"
)

func member(perm, id, slug, name string) map[string]any {
	return map[string]any{"permission": perm,
		"workspace": map[string]any{"uuid": id, "slug": slug, "name": name}}
}

func repoAnswer(id, full, wsID string, private bool) map[string]any {
	ws, _, _ := strings.Cut(full, "/")
	return map[string]any{"uuid": id, "full_name": full, "is_private": private,
		"workspace":  map[string]any{"uuid": wsID, "slug": ws},
		"mainbranch": map[string]any{"name": "main"}}
}

// connectSetup is a fake answering the two lists with whatever the test
// gives, paged by the fake's pageLen.
func connectSetup(t *testing.T, f *fake, workspaces, repos []map[string]any) (*Adapter, *syncBuffer) {
	t.Helper()
	f.extra = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/2.0/user/permissions/workspaces":
			f.page(w, r, workspaces)
		case "/2.0/repositories/acme", "/2.0/repositories/" + wsUUID:
			f.page(w, r, repos)
		default:
			return false
		}
		return true
	}
	return setup(t, f)
}

func TestConnectableWorkspaces(t *testing.T) {
	t.Parallel()
	f := &fake{pageLen: 2}
	a, logs := connectSetup(t, f, []map[string]any{
		member("owner", wsUUID, "acme", "Acme"),
		member("collaborator", otherWS, "theirs", "Theirs"),
		member("admin", otherWS, "adm", "Adm"), // not a level it knows
		member("owner", otherWS, "second", "Second\x00"),
	}, nil)
	got, err := a.ConnectableWorkspaces(context.Background(), userTok)
	if err != nil {
		t.Fatal(err)
	}
	want := []Workspace{{ID: wsUUID, Slug: "acme", Name: "Acme"}, {ID: otherWS, Slug: "second"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("workspaces = %+v, want %+v", got, want)
	}
	if len(f.calls) != 2 {
		t.Errorf("read %d pages, want 2", len(f.calls))
	}
	for i, au := range f.auth {
		if au != "Bearer "+userTok {
			t.Errorf("call %d sent Authorization %q, want the person's token", i, au)
		}
	}
	if !strings.Contains(f.queries[0], "owner") {
		t.Errorf("query %q doesn't ask for owners", f.queries[0])
	}
	noSecret(t, logs, nil)
	if strings.Contains(logs.String(), userTok) {
		t.Error("the person's token shows in the log")
	}
}

func TestConnectableWorkspacesFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ok := []map[string]any{member("owner", wsUUID, "acme", "Acme")}

	t.Run("no token sends nothing", func(t *testing.T) {
		t.Parallel()
		f := &fake{}
		a, _ := connectSetup(t, f, ok, nil)
		if _, err := a.ConnectableWorkspaces(ctx, ""); err == nil {
			t.Error("no error without a token")
		}
		if f.callCount() != 0 {
			t.Error("a request was sent without a token")
		}
	})
	for _, st := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(st), func(t *testing.T) {
			t.Parallel()
			f := &fake{status: map[string]int{"/2.0/user/permissions/workspaces": st}}
			a, logs := connectSetup(t, f, ok, nil)
			ws, err := a.ConnectableWorkspaces(ctx, userTok)
			if err == nil || ws != nil {
				t.Fatalf("got %v, %v; want an error", ws, err)
			}
			if st != http.StatusInternalServerError && !strings.Contains(err.Error(), "again") && !strings.Contains(err.Error(), "pick") {
				t.Errorf("error %q doesn't say what to do", err)
			}
			if strings.Contains(err.Error()+logs.String(), userTok) {
				t.Error("the token shows in an error or the log")
			}
		})
	}
	for name, bad := range map[string][]map[string]any{
		"no uuid": {member("owner", "", "acme", "Acme")},
		"no slug": {member("owner", wsUUID, "../x", "Acme")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, _ := connectSetup(t, &fake{}, bad, nil)
			if ws, err := a.ConnectableWorkspaces(ctx, userTok); err == nil || ws != nil {
				t.Errorf("got %v, %v; want an error", ws, err)
			}
		})
	}
	t.Run("over the cap", func(t *testing.T) {
		t.Parallel()
		a, _ := connectSetup(t, &fake{maxItems: 1, pageLen: 1}, []map[string]any{
			member("owner", wsUUID, "acme", "Acme"), member("owner", otherWS, "b", "B"),
		}, nil)
		ws, err := a.ConnectableWorkspaces(ctx, userTok)
		if !errors.Is(err, errConnectTooMany) || ws != nil {
			t.Errorf("got %v, %v; want the too-many error and no list", ws, err)
		}
	})
}

func TestWorkspaceRepos(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repos := []map[string]any{
		repoAnswer(repoUUID, "acme/app", wsUUID, true),
		repoAnswer("{44444444-4444-4444-4444-444444444444}", "acme/site", wsUUID, false),
	}
	for _, ws := range []string{"acme", wsUUID} {
		f := &fake{pageLen: 1}
		a, logs := connectSetup(t, f, nil, repos)
		got, err := a.WorkspaceRepos(ctx, userTok, ws)
		if err != nil {
			t.Fatalf("%s: %v", ws, err)
		}
		want := []codehost.Repo{
			{ID: repoUUID, OwnerID: wsUUID, Path: "acme/app", DefaultBranch: "main", Visibility: codehost.Private, WebURL: DefaultWeb + "/acme/app"},
			{ID: "{44444444-4444-4444-4444-444444444444}", OwnerID: wsUUID, Path: "acme/site", DefaultBranch: "main", Visibility: codehost.Public, WebURL: DefaultWeb + "/acme/site"},
		}
		if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("%s: repos = %+v, want %+v", ws, got, want)
		}
		if len(f.calls) != 2 {
			t.Errorf("%s: read %d pages, want 2", ws, len(f.calls))
		}
		for _, au := range f.auth {
			if au != "Bearer "+userTok {
				t.Errorf("%s: Authorization %q, want the person's token", ws, au)
			}
		}
		if strings.Contains(logs.String(), userTok) {
			t.Error("the token shows in the log")
		}
	}
}

func TestWorkspaceReposFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	good := []map[string]any{repoAnswer(repoUUID, "acme/app", wsUUID, true)}

	t.Run("no token sends nothing", func(t *testing.T) {
		t.Parallel()
		f := &fake{}
		a, _ := connectSetup(t, f, nil, good)
		if _, err := a.WorkspaceRepos(ctx, "", "acme"); err == nil || f.callCount() != 0 {
			t.Errorf("err %v, %d calls", err, f.callCount())
		}
	})
	t.Run("a name that isn't one sends nothing", func(t *testing.T) {
		t.Parallel()
		f := &fake{}
		a, _ := connectSetup(t, f, nil, good)
		for _, w := range []string{"", "..", "a/b", "a?x"} {
			if _, err := a.WorkspaceRepos(ctx, userTok, w); !errors.Is(err, codehost.ErrNotFound) {
				t.Errorf("%q: %v, want ErrNotFound", w, err)
			}
		}
		if f.callCount() != 0 {
			t.Error("a bad workspace name was sent to Bitbucket")
		}
	})
	for _, st := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(st), func(t *testing.T) {
			t.Parallel()
			a, logs := connectSetup(t, &fake{status: map[string]int{"/2.0/repositories/acme": st}}, nil, good)
			got, err := a.WorkspaceRepos(ctx, userTok, "acme")
			if err == nil || got != nil {
				t.Fatalf("got %v, %v; want an error", got, err)
			}
			if st == http.StatusNotFound && !errors.Is(err, codehost.ErrNotFound) {
				t.Errorf("404 = %v, want ErrNotFound", err)
			}
			if strings.Contains(err.Error()+logs.String(), userTok) {
				t.Error("the token shows in an error or the log")
			}
		})
	}
	for _, tc := range []struct {
		name string
		ws   string // how the workspace is asked for
		bad  []map[string]any
	}{
		{"another workspace's repository by UUID", wsUUID, []map[string]any{repoAnswer(repoUUID, "acme/app", otherWS, true)}},
		{"a repository of another path by name", "acme", []map[string]any{repoAnswer(repoUUID, "other/app", wsUUID, true)}},
		{"repositories of two workspaces", "acme", []map[string]any{
			repoAnswer(repoUUID, "acme/app", wsUUID, true), repoAnswer(otherWS, "acme/b", otherWS, true)}},
		{"no repository UUID", "acme", []map[string]any{repoAnswer("", "acme/app", wsUUID, true)}},
		{"no full name", "acme", []map[string]any{repoAnswer(repoUUID, "", wsUUID, true)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, _ := connectSetup(t, &fake{}, nil, tc.bad)
			if got, err := a.WorkspaceRepos(ctx, userTok, tc.ws); err == nil || got != nil {
				t.Errorf("got %v, %v; want an error", got, err)
			}
		})
	}
	t.Run("over the cap", func(t *testing.T) {
		t.Parallel()
		a, _ := connectSetup(t, &fake{maxItems: 1, pageLen: 1}, nil, []map[string]any{
			repoAnswer(repoUUID, "acme/a", wsUUID, true), repoAnswer(otherWS, "acme/b", wsUUID, true),
		})
		got, err := a.WorkspaceRepos(ctx, userTok, "acme")
		if !errors.Is(err, errConnectTooMany) || got != nil {
			t.Errorf("got %v, %v; want the too-many error and no list", got, err)
		}
	})
}
