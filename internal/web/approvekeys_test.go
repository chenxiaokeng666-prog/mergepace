package web

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/launcher"
)

// downKeys is a shared key database that can't be read.
type downKeys struct{ sharedKeys }

func (*downKeys) Keys(context.Context, []string) ([]agenttoken.Issued, error) {
	return nil, errors.New("database down")
}

// keyMakers reads the keys of approvals made before their maker's account
// ID was kept in one batch: keys made on another server copy are read
// together, keys with a maker ID and connector sessions aren't read, and a
// key that can't be read is left out (its maker unknown: fail closed).
func TestKeyMakersReadsInOneBatch(t *testing.T) {
	t.Parallel()

	now := time.Now()
	db := &sharedKeys{rows: map[string]agenttoken.Issued{}}
	for _, n := range []string{"k1", "k2", "k3"} {
		db.rows[n] = agenttoken.Issued{Nonce: n, Repo: "acme/app", By: "maker-" + n, Issued: now, Expires: now.Add(time.Hour)}
	}
	s := &Server{Issued: &agenttoken.Registry{}}
	if err := s.Issued.UseBackend(context.Background(), db, now); err != nil {
		t.Fatal(err)
	}
	list := []approvals.Approval{
		{Agent: "a1", TokenNonce: "k1"},
		{Agent: "a2", TokenNonce: "k2"},
		{Agent: "a3", TokenNonce: "k3", MakerID: 9}, // maker known: not read
		{Agent: "octo/session"},                     // connector session: no key
		{Agent: "a4", TokenNonce: "gone"},
	}
	db.mu.Lock()
	before := db.reads
	db.mu.Unlock()
	got := s.keyMakers(context.Background(), list)
	db.mu.Lock()
	reads := db.reads - before
	db.mu.Unlock()
	if reads != 1 {
		t.Errorf("read the keys in %d queries, want 1", reads)
	}
	if got["k1"].By != "maker-k1" || got["k2"].By != "maker-k2" {
		t.Errorf("makers = %+v, want k1 and k2 named", got)
	}
	if _, ok := got["k3"]; ok {
		t.Error("a key whose maker ID is kept was read")
	}
	if _, ok := got["gone"]; ok {
		t.Error("a key nobody holds was named")
	}

	// The database is down: no maker is known.
	s = &Server{Issued: &agenttoken.Registry{}}
	if err := s.Issued.UseBackend(context.Background(), &downKeys{sharedKeys{rows: map[string]agenttoken.Issued{}}}, now); err != nil {
		t.Fatal(err)
	}
	if got := s.keyMakers(context.Background(), list); len(got) != 0 {
		t.Errorf("with the database down: %+v, want no maker known", got)
	}

	// Without the key list, nothing is read.
	if got := (&Server{}).keyMakers(context.Background(), list); got != nil {
		t.Errorf("without keys: %+v, want nil", got)
	}
}

// #3202: two reviewer runs in a row that each got their approval key, asked
// start_info again ("its key was given already") and approved without a
// key are refused as before (nothing gets looser), and hold their launcher
// as no_key, not same_account: start_info records the second ask. When
// that record can't be written, the hold stays same_account.
func TestStartInfoAskedAgainHoldsNoKey(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		failing bool // the asked-again record can't be written
		want    dispatch.CantApprove
	}{
		{"recorded", false, dispatch.CantApproveNoKey},
		{"record fails", true, dispatch.CantApproveSameAccount},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, db := reviewerKeySite(t, "octo", 1)
			ctx, octo := context.Background(), connectorCtx("octo", 1)
			ks := withKeyStates(db)
			app.Launch.Store = ks
			older := time.Now().Add(-30 * time.Minute)
			ks.addStart(launcher.Start{ID: "s-00000000a0", Repo: "acme/app", LauncherID: "l-1", Role: launcher.RoleReviewer, Rule: "review", PR: 42, Head: "abc123", At: older, Result: launcher.ResultSent})
			for _, id := range []string{"s-00000000a0", "s-00000000a1"} {
				if ans := startInfoAs(t, app, id); ans.ApprovalKey == "" {
					t.Fatalf("%s: no key on the first ask (%q)", id, ans.ApprovalKeyMissing)
				}
				ks.mu.Lock()
				if c.failing {
					ks.againErr = errors.New("database down")
				}
				ks.mu.Unlock()
				ans := startInfoAs(t, app, id)
				ks.mu.Lock()
				again := ks.again[callInKey("acme/app", id)]
				for i := range ks.starts {
					if ks.starts[i].ID == id {
						ks.starts[i].MCPID, ks.starts[i].MCPLogin = 1, "octo" // its call-in, saved in the background
					}
				}
				ks.mu.Unlock()
				if ans.ApprovalKey != "" || ans.ApprovalKeyMissing != keyMissingGivenAlready || again == c.failing {
					t.Fatalf("%s asked again: key %v, missing %q, recorded %v", id, ans.ApprovalKey != "", ans.ApprovalKeyMissing, again)
				}
				// Without its key the run's approval is still refused.
				if _, err := app.approveAs(octo, "octo/rev-"+id); err == nil || err.Error() != errAccountClaimed.Error() {
					t.Fatalf("%s: connector approval of an account that claimed: %v", id, err)
				}
			}
			starts, err := db.RecentStarts(ctx, "acme/app", time.Now().Add(-dispatch.BudgetWindow))
			if err != nil {
				t.Fatal(err)
			}
			got := app.ReviewersCantApprove(ctx, "acme/app", []launcher.Launcher{db.saved["l-1"]}, starts)
			if got["l-1"] != c.want {
				t.Fatalf("named %v, want l-1 as %q", got, c.want)
			}
		})
	}
}
