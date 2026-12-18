package azuredevops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

// permissionsFake is Azure DevOps for Access: the repositories of
// fakeAzureDevOps's "Web App" project, and the permission evaluation of
// the connection's own account, which holds the bits in held on every
// repository. answer, when set, replaces the evaluation's answer
// ("forbidden", "boom", "short", "other-token", "reordered").
type permissionsFake struct {
	held   int64
	answer string
	evals  atomic.Int32
}

func (f *permissionsFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Query().Get("api-version") != "7.0" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch p := r.URL.EscapedPath(); p {
	case "/acme/Web%20App/_apis/git/repositories/api":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": strings.ToUpper(repoID), "name": "api",
			"project": map[string]any{"id": strings.ToUpper(projectID), "name": "Web App"}})
	case "/acme/Web%20App/_apis/git/repositories/old":
		_ = json.NewEncoder(w).Encode(map[string]any{"id": disabledID, "name": "old", "isDisabled": true,
			"project": map[string]any{"id": projectID, "name": "Web App"}})
	case "/acme/Web%20App/_apis/git/repositories/hidden":
		w.WriteHeader(http.StatusForbidden)
	case "/acme/Web%20App/_apis/git/repositories/broken":
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom ` + token + `"}`))
	case "/acme/_apis/security/permissionevaluationbatch":
		f.evals.Add(1)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var in evaluationBatchJSON
		if err := json.Unmarshal(b, &in); err != nil || in.AlwaysAllowAdministrators {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch f.answer {
		case "forbidden":
			w.WriteHeader(http.StatusForbidden)
			return
		case "boom":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"boom ` + token + `"}`))
			return
		}
		for i := range in.Evaluations {
			e := &in.Evaluations[i]
			e.Value = e.Namespace == gitNamespace && e.Token == "repoV2/"+projectID+"/"+repoID &&
				e.Permissions != 0 && f.held&e.Permissions == e.Permissions
			if f.answer == "other-token" {
				e.Token += "/other"
			}
		}
		switch f.answer {
		case "short":
			in.Evaluations = in.Evaluations[:1]
		case "reordered":
			in.Evaluations[0], in.Evaluations[1] = in.Evaluations[1], in.Evaluations[0]
		}
		_ = json.NewEncoder(w).Encode(in)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func permissionsAdapter(t *testing.T, f *permissionsFake) *Adapter {
	t.Helper()
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	return newAdapter(t, srv)
}

func TestAsksIsEmpty(t *testing.T) {
	t.Parallel()
	a := permissionsAdapter(t, &permissionsFake{})
	asks, err := a.Asks(context.Background())
	if err != nil || asks == nil || len(asks) != 0 {
		t.Fatalf("Asks = %v, %v; want an empty list and no error", asks, err)
	}
}

func TestAccessByTheConnectionsPermissions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		held  int64
		write bool
	}{
		{"write", permRead | permContribute, true},
		{"admin", permRead | permContribute | permManagePermissions, true},
		{"read only", permRead, false},
		{"contribute without read", permContribute, false},
		{"nothing", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := permissionsAdapter(t, &permissionsFake{held: tc.held})
			acc, err := a.Access(context.Background(), "acme/Web App/api")
			if err != nil {
				t.Fatal(err)
			}
			want := map[codehost.Need]bool{
				codehost.Labels: false, codehost.StatusIssue: false,
				codehost.CIAgents: tc.write, codehost.Workflows: tc.write,
			}
			if len(acc.Allowed) != len(want) {
				t.Fatalf("Allowed = %v, want %v", acc.Allowed, want)
			}
			for n, v := range want {
				if got, ok := acc.Allowed[n]; !ok || got != v {
					t.Errorf("Allowed[%s] = %v (set %v), want %v", n, got, ok, v)
				}
			}
			if acc.URL != "" {
				t.Errorf("URL = %q, want none", acc.URL)
			}
		})
	}
}

func TestAccessFailsClosed(t *testing.T) {
	t.Parallel()
	all := int64(permRead | permContribute | permManagePermissions)
	for _, tc := range []struct {
		name, repo, answer string
		gone               bool // the error says to connect again
	}{
		{"repository it can't see", "acme/Web App/hidden", "", true},
		{"repository not there", "acme/Web App/missing", "", true},
		{"disabled repository", "acme/Web App/old", "", true},
		{"another organization", "other/Web App/api", "", true},
		{"not a path", "acme/api", "", true},
		{"repository read fails", "acme/Web App/broken", "", false},
		{"evaluation refused", "acme/Web App/api", "forbidden", true},
		{"evaluation fails", "acme/Web App/api", "boom", false},
		{"evaluation cut short", "acme/Web App/api", "short", false},
		{"evaluation of another token", "acme/Web App/api", "other-token", false},
		{"evaluation out of order", "acme/Web App/api", "reordered", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := permissionsAdapter(t, &permissionsFake{held: all, answer: tc.answer})
			acc, err := a.Access(context.Background(), tc.repo)
			if err == nil {
				t.Fatalf("Access = %v, want an error", acc)
			}
			for n, v := range acc.Allowed {
				if v {
					t.Errorf("%s allowed on a failed read", n)
				}
			}
			noSecret(t, tc.name, err)
			if gone := errors.Is(err, codehost.ErrNotFound); gone != tc.gone {
				t.Errorf("err = %v; not found %v, want %v", err, gone, tc.gone)
			}
			if tc.gone && !strings.Contains(err.Error(), "connect the organization again") {
				t.Errorf("err = %q, want it to say what to do next", err)
			}
		})
	}
}

func TestAccessWithoutAWorkingConnection(t *testing.T) {
	t.Parallel()
	f := &permissionsFake{held: permRead | permContribute}
	a := permissionsAdapter(t, f)
	a.token = func(context.Context) (string, error) { return "", errors.New("sealed " + token) }
	acc, err := a.Access(context.Background(), "acme/Web App/api")
	if err == nil || len(acc.Allowed) != 0 {
		t.Fatalf("Access = %v, %v; want an error and nothing allowed", acc, err)
	}
	noSecret(t, "no connection", err)
	if f.evals.Load() != 0 {
		t.Errorf("evaluations sent without a connection: %d", f.evals.Load())
	}
}
