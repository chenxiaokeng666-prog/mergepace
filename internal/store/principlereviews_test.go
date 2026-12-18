package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/testdb"
)

// A review's failing answer is kept per head (any case), read by another
// server copy after a restart, kept apart from the rule checks' results,
// and dropped for the pull request's older heads (#5528).
func TestPrincipleReviewAnswers(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	want := []PrincipleResult{
		{ID: "repo:p1", Result: "fail", Reason: "the review by octo fails it: `no tests`"},
		{ID: "repo:p2", Result: "waiting_for_review"},
	}
	if err := db.SavePrincipleReviewAnswers(ctx, "acme/app", 1, "aaa", "", want, t0); err == nil {
		t.Fatal("saved answers without the principles' version")
	}
	if err := db.SavePrincipleReviewAnswers(ctx, "Acme/App", 1, "AAA", "r1", want, t0); err != nil {
		t.Fatal(err)
	}
	// Another copy (a restart) reads them.
	other := openTest(t, url)
	v, got, ok, err := other.PrincipleReviewAnswers(ctx, "acme/app", 1, "aaa")
	if err != nil || !ok || v != "r1" || !reflect.DeepEqual(got, want) {
		t.Fatalf("other copy read %q %+v %v %v, want r1 %+v", v, got, ok, err, want)
	}
	// They are not the rule checks' results.
	if _, _, ok, err := other.PrincipleResults(ctx, "acme/app", 1, "aaa"); err != nil || ok {
		t.Fatalf("review answers read as rule results: %v %v", ok, err)
	}
	// A newer head drops the older head's answers.
	if err := other.SavePrincipleReviewAnswers(ctx, "acme/app", 1, "bbb", "r1", want[1:], t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := db.PrincipleReviewAnswers(ctx, "acme/app", 1, "aaa"); err != nil || ok {
		t.Fatalf("the older head's answers were kept: %v %v", ok, err)
	}
	if _, got, ok, _ := db.PrincipleReviewAnswers(ctx, "acme/app", 1, "bbb"); !ok || len(got) != 1 {
		t.Fatalf("newer head: %+v %v", got, ok)
	}
}
