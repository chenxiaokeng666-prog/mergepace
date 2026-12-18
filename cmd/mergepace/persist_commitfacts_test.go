package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
)

// #3509: a commit's accounts and a pull request's changes are saved in
// the database: a restart or another server copy reads them there and
// asks GitHub nothing. Before the database is up every call fails, and
// the client reads GitHub as without it.
func TestCommitFactsDBAcrossCopies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	none := commitFactsDB{func() *store.DB { return nil }}
	if _, _, err := none.CommitFact(ctx, "a", "o/r", "accounts", "k", time.Now()); err == nil {
		t.Fatal("no error reading before the database is up")
	}
	if err := none.SaveCommitFact(ctx, github.CommitFact{API: "a", Repo: "o/r", Kind: "accounts", Key: "k", Saved: time.Now()}, time.Now()); err == nil {
		t.Fatal("no error saving before the database is up")
	}
	if err := none.PruneCommitFacts(ctx, time.Now()); err == nil {
		t.Fatal("no error pruning before the database is up")
	}

	var mu sync.Mutex
	reads := 0
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reads++
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/files"):
			fmt.Fprint(w, `[{"filename":"a.go","patch":"@@ -1 +1 @@\n-x\n+y"},{"filename":"b.go","previous_filename":"old.go","patch":"@@"}]`)
		case strings.Contains(r.URL.Path, "/commits/"):
			fmt.Fprint(w, `{"author":{"login":"ann","id":7},"committer":{"login":"bob","id":8}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	count := func() int { mu.Lock(); defer mu.Unlock(); return reads }

	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	newCopy := func() *github.Client {
		c := &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Log: quiet}
		c.KeepCommitFacts(commitFactsDB{func() *store.DB { return db }})
		return c
	}
	head, base := strings.Repeat("a", 40), strings.Repeat("b", 40)
	read := func(c *github.Client) (github.PullChanges, github.CommitPerson, github.CommitPerson) {
		t.Helper()
		ch, err := c.PullChangesAt(ctx, "Acme", "App", 5, head, base)
		if err != nil {
			t.Fatal(err)
		}
		a, cm, err := c.CommitAccounts(ctx, "acme", "app", head)
		if err != nil {
			t.Fatal(err)
		}
		return ch, a, cm
	}

	ch, a, cm := read(newCopy())
	if n := count(); n != 2 {
		t.Fatalf("the first copy asked GitHub %d times; want 2", n)
	}
	ch2, a2, cm2 := read(newCopy())
	if n := count(); n != 2 {
		t.Fatalf("a new copy asked GitHub %d more times; want 0", n-2)
	}
	if strings.Join(ch2.Files, ",") != "a.go,b.go,old.go" || ch2.Entries != ch.Entries || a2 != a || cm2 != cm || a2.Login != "ann" || cm2.ID != 8 {
		t.Fatalf("read back %+v %+v %+v; want %+v %+v %+v", ch2, a2, cm2, ch, a, cm)
	}
	// Saved under the repository as owner/name in lower case, so deleting
	// an organization's data finds it.
	if _, ok, err := db.CommitFact(ctx, srv.URL, "acme/app", "accounts", head, time.Now()); err != nil || !ok {
		t.Fatalf("the accounts aren't saved under acme/app: %v %v", ok, err)
	}
}
