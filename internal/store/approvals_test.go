package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/testdb"
)

// #1631: an approval keeps the base it was given on; approving the same
// commit again on another base replaces it (the stale one no longer counts
// or clashes), and one saved before bases were recorded reads as "".
func TestApprovalBase(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	a := approvals.Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/rev", At: now, TokenNonce: "k1", Base: "release"}
	if _, clash, err := db.Approvals().Add(ctx, a); err != nil || clash {
		t.Fatal(clash, err)
	}
	if got, err := db.Approvals().For(ctx, "acme/app", 7, "abc"); err != nil || len(got) != 1 || got[0].Base != "release" {
		t.Fatalf("for: %+v %v", got, err)
	}
	// The same name through another key on a new base: no clash with the
	// stale approval, which it replaces.
	a.Base, a.TokenNonce, a.At = "main", "k2", now.Add(time.Second)
	if _, clash, err := db.Approvals().Add(ctx, a); err != nil || clash {
		t.Fatalf("new base: %v %v", clash, err)
	}
	got, err := db.Approvals().For(ctx, "acme/app", 7, "abc")
	if err != nil || len(got) != 1 || got[0].Base != "main" || got[0].TokenNonce != "k2" {
		t.Fatalf("after the new base: %+v %v", got, err)
	}

	// AddApprovals and LoadApprovals keep the base; a row without one (saved
	// before #1631) reads as "".
	old := approvals.Approval{Repo: "acme/app", PR: 8, SHA: "def", Agent: "octo/rev", At: now, TokenNonce: "k1"}
	based := approvals.Approval{Repo: "acme/app", PR: 9, SHA: "def", Agent: "octo/rev", At: now, TokenNonce: "k1", Base: "main"}
	if err := db.AddApprovals(ctx, []approvals.Approval{old, based}, now); err != nil {
		t.Fatal(err)
	}
	all, err := db.LoadApprovals(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	bases := map[int]string{}
	for _, l := range all {
		bases[l.PR] = l.Base
	}
	if b, ok := bases[8]; !ok || b != "" {
		t.Errorf("old approval: base %q (%v), want \"\"", b, ok)
	}
	if bases[9] != "main" || bases[7] != "main" {
		t.Errorf("bases = %v", bases)
	}
}

func TestApprovalKeepsRulesVersion(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	a := approvals.Approval{Repo: "acme/app", PR: 9, SHA: "abc", Agent: "octo/rev", At: time.Now().UTC().Truncate(time.Microsecond), TokenNonce: "k1", RulesVersion: "r-1"}
	if _, clash, err := db.Approvals().Add(ctx, a); err != nil || clash {
		t.Fatal(clash, err)
	}
	got, err := db.Approvals().For(ctx, "acme/app", 9, "abc")
	if err != nil || len(got) != 1 || got[0].RulesVersion != "r-1" {
		t.Fatalf("for: %+v %v", got, err)
	}
	all, err := db.LoadApprovals(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range all {
		found = found || (x.PR == 9 && x.RulesVersion == "r-1")
	}
	if !found {
		t.Fatalf("load lost the rules version: %+v", all)
	}
}

// #3723: a reviewer's principle answers are kept with its approval, through
// Add and For, AddApprovals and LoadApprovals, and a second database
// handle (a restart, or another server copy) reads them back. An approval
// without answers reads none.
func TestApprovalKeepsPrinciples(t *testing.T) {
	t.Parallel()

	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	answers := []approvals.Answer{{ID: "repo:p2", Result: approvals.AnswerPass}, {ID: "org:p1", Result: approvals.AnswerFail, Reason: "adds a call outside internal/integration"}}
	a := approvals.Approval{Repo: "acme/app", PR: 11, SHA: "abc", Agent: "octo/rev", At: now, TokenNonce: "k1", Base: "main", Principles: answers}
	if _, clash, err := db.Approvals().Add(ctx, a); err != nil || clash {
		t.Fatal(clash, err)
	}
	plain := approvals.Approval{Repo: "acme/app", PR: 11, SHA: "abc", Agent: "octo/other", At: now, TokenNonce: "k2", Base: "main"}
	if _, clash, err := db.Approvals().Add(ctx, plain); err != nil || clash {
		t.Fatal(clash, err)
	}
	batch := approvals.Approval{Repo: "acme/app", PR: 12, SHA: "def", Agent: "octo/rev", At: now, TokenNonce: "k1", Base: "main", Principles: answers[:1]}
	if err := db.AddApprovals(ctx, []approvals.Approval{batch}, now); err != nil {
		t.Fatal(err)
	}

	again := openTest(t, url)
	got, err := again.Approvals().For(ctx, "acme/app", 11, "abc")
	if err != nil || len(got) != 2 {
		t.Fatalf("for: %+v %v", got, err)
	}
	for _, g := range got {
		switch g.Agent {
		case "octo/rev":
			if !reflect.DeepEqual(g.Principles, answers) {
				t.Errorf("answers after a restart = %+v, want %+v", g.Principles, answers)
			}
		default:
			if g.Principles != nil {
				t.Errorf("an approval without answers reads %+v", g.Principles)
			}
		}
	}
	all, err := again.LoadApprovals(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range all {
		if x.PR == 12 {
			found = reflect.DeepEqual(x.Principles, answers[:1])
		}
	}
	if !found {
		t.Errorf("AddApprovals then LoadApprovals lost the answers: %+v", all)
	}
}
