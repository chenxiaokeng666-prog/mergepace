package github

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
)

// orgMembership answers a membership of the organization orgID naming the
// account userID (0 leaves either out).
func orgMembership(state, role string, userID, orgID int64) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		user, org := `{"login":"x"}`, `{"login":"acme"}`
		if userID != 0 {
			user = `{"login":"x","id":` + strconv.FormatInt(userID, 10) + `}`
		}
		if orgID != 0 {
			org = `{"login":"acme","id":` + strconv.FormatInt(orgID, 10) + `}`
		}
		w.Write([]byte(`{"state":"` + state + `","role":"` + role + `","user":` + user + `,"organization":` + org + `}`))
	}
}

func TestIsOwnerAdmin(t *testing.T) {
	t.Parallel()
	const acme = 50 // the organization's account ID
	var asked atomic.Int32
	counted := func(f func(http.ResponseWriter)) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { asked.Add(1); f(w) }
	}
	c := orgFake(t, map[string]func(http.ResponseWriter){
		"ada":      counted(orgMembership("active", "admin", 7, acme)),
		"bob":      counted(orgMembership("active", "member", 8, acme)),
		"cy":       counted(orgMembership("pending", "admin", 9, acme)),
		"renamed":  counted(orgMembership("active", "admin", 99, acme)), // the login is someone else's now
		"noid":     counted(orgMembership("active", "admin", 0, acme)),
		"otherorg": counted(orgMembership("active", "admin", 11, 51)), // an answer about another organization
		"noorg":    counted(orgMembership("active", "admin", 12, 0)),
		"forbid":   counted(refuse(http.StatusForbidden)), // "Members: read" not accepted yet
		"broken":   counted(refuse(http.StatusInternalServerError)),
		"garbled":  counted(func(w http.ResponseWriter) { w.Write([]byte("not json")) }),
	})
	ctx := context.Background()
	for _, tc := range []struct {
		login   string
		userID  int64
		want    bool
		wantErr error // nil: none; errAny: some error
	}{
		{"ada", 7, true, nil},
		{"bob", 8, false, nil},
		{"cy", 9, false, nil},
		{"renamed", 10, false, nil},
		{"noid", 13, false, nil},
		{"otherorg", 11, false, nil},
		{"noorg", 12, false, nil},
		{"nobody", 14, false, nil}, // 404: not a member
		{"forbid", 15, false, ErrNoMembersRead},
		{"broken", 16, false, errAny},
		{"garbled", 17, false, errAny},
	} {
		got, err := c.IsOwnerAdmin(ctx, tc.userID, tc.login, acme, "acme", "app")
		if got != tc.want {
			t.Errorf("%s: %v, want %v", tc.login, got, tc.want)
		}
		switch {
		case tc.wantErr == nil && err != nil:
			t.Errorf("%s: error %v, want none", tc.login, err)
		case tc.wantErr == errAny && err == nil:
			t.Errorf("%s: no error, want one", tc.login)
		case tc.wantErr != nil && tc.wantErr != errAny && !errors.Is(err, tc.wantErr):
			t.Errorf("%s: error %v, want %v", tc.login, err, tc.wantErr)
		}
	}

	// A person's own account: yes for that person only, with no read.
	before := asked.Load()
	if ok, err := c.IsOwnerAdmin(ctx, 42, "solo", 42, "solo", "site"); !ok || err != nil {
		t.Errorf("own account: %v, %v; want yes", ok, err)
	}
	// Anyone else is asked of the code host, which can't place them in an
	// organization (this fake has no token for it): no.
	if ok, _ := c.IsOwnerAdmin(ctx, 43, "solo", 42, "solo", "site"); ok {
		t.Error("another person on a personal account: yes, want no")
	}
	// Logins that can't be one and missing IDs are never sent.
	for _, bad := range []struct {
		login           string
		userID, owner   int64
		repoOwner, repo string
	}{
		{"..", 7, acme, "acme", "app"},
		{"a/b", 7, acme, "acme", "app"},
		{"ada", 0, acme, "acme", "app"},
		{"ada", 7, 0, "acme", "app"},
		{"ada", 7, acme, "..", "app"},
	} {
		if ok, err := c.IsOwnerAdmin(ctx, bad.userID, bad.login, bad.owner, bad.repoOwner, bad.repo); ok || err != nil {
			t.Errorf("%+v: %v, %v; want no", bad, ok, err)
		}
	}
	if n := asked.Load() - before; n != 0 {
		t.Errorf("%d reads for answers needing none", n)
	}
}

// errAny stands for any error in TestIsOwnerAdmin's table.
var errAny = errors.New("any error")
