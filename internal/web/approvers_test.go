package web

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/github"
)

func approversServer(list []string, err error, calls *int) *Server {
	s := &Server{}
	s.approversFn = func(ctx context.Context, owner, name string) ([]string, error) {
		*calls++
		return list, err
	}
	return s
}

func TestApproversBesidesOpener(t *testing.T) {
	t.Parallel()

	calls := 0
	s := approversServer([]string{"Ann", "bob"}, nil, &calls)
	ctx := context.Background()
	if n, ok := s.approversBesides(ctx, "o/r", "ann", nil); !ok || n != 1 {
		t.Errorf("opener among them: got %d, %v; want 1", n, ok)
	}
	if n, ok := s.approversBesides(ctx, "o/r", "carl", nil); !ok || n != 2 {
		t.Errorf("opener not among them: got %d, %v; want 2", n, ok)
	}
	if n, ok := s.approversForRules(ctx, "o/r", nil); !ok || n != 1 {
		t.Errorf("rules: got %d, %v; want 1", n, ok)
	}
	if calls != 1 {
		t.Errorf("read %d times; want 1 (cached)", calls)
	}
}

func TestApproversReviewerAccountsAreNotPeople(t *testing.T) {
	t.Parallel()

	calls := 0
	s := approversServer([]string{"ann", "reviewer-bot"}, nil, &calls)
	if n, ok := s.approversBesides(context.Background(), "o/r", "ann", []string{"Reviewer-Bot"}); !ok || n != 0 {
		t.Errorf("got %d, %v; want 0 known", n, ok)
	}
}

func TestApproversSoloOwnerIsZeroForRules(t *testing.T) {
	t.Parallel()

	calls := 0
	s := approversServer([]string{"ann"}, nil, &calls)
	if n, ok := s.approversForRules(context.Background(), "o/r", nil); !ok || n != 0 {
		t.Errorf("got %d, %v; want 0 known", n, ok)
	}
}

func TestApproversUnknownOnFailureAndNotCached(t *testing.T) {
	t.Parallel()

	calls := 0
	s := approversServer(nil, errors.New("refused"), &calls)
	ctx := context.Background()
	if n, ok := s.approversBesides(ctx, "o/r", "ann", nil); ok || n != 0 {
		t.Errorf("got %d, %v; want unknown", n, ok)
	}
	if _, ok := s.approversForRules(ctx, "o/r", nil); ok {
		t.Error("rules: want unknown")
	}
	if calls != 2 {
		t.Errorf("read %d times; want 2 (a failure isn't cached)", calls)
	}
}

// A list too long to count stays unknown for the TTL: a big repository
// isn't read again on every page view.
func TestApproversTooLongToCountIsCached(t *testing.T) {
	t.Parallel()

	calls := 0
	s := approversServer(nil, fmt.Errorf("%w in o/r", github.ErrApproversUnknown), &calls)
	now := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	ctx := context.Background()
	if _, ok := s.approversBesides(ctx, "o/r", "ann", nil); ok {
		t.Error("want unknown")
	}
	if _, ok := s.approversForRules(ctx, "o/r", nil); ok {
		t.Error("rules: want unknown")
	}
	if calls != 1 {
		t.Errorf("read %d times; want 1 (not known is kept)", calls)
	}
	now = now.Add(approversTTL)
	s.approverLogins(ctx, "o/r", nil)
	if calls != 2 {
		t.Errorf("read %d times at 15 minutes; want 2 (expired)", calls)
	}
}

func TestApproversNoClientIsUnknown(t *testing.T) {
	t.Parallel()

	s := &Server{}
	if _, ok := s.approversBesides(context.Background(), "o/r", "ann", nil); ok {
		t.Error("want unknown without a GitHub client")
	}
}

func TestApproversCapAfterReviewerAccounts(t *testing.T) {
	t.Parallel()

	calls := 0
	list := []string{"reviewer-1", "reviewer-2"}
	for i := 0; i < github.MaxApprovers+3; i++ {
		list = append(list, fmt.Sprintf("u%d", i))
	}
	s := approversServer(list, nil, &calls)
	logins, ok := s.approverLogins(context.Background(), "o/r", []string{"Reviewer-1", "reviewer-2"})
	if !ok || len(logins) != github.MaxApprovers || logins[0] != "u0" {
		t.Errorf("got %v, %v; want %d people after leaving out the reviewer accounts", logins, ok, github.MaxApprovers)
	}
	if n, ok := s.approversBesides(context.Background(), "o/r", "u0", []string{"reviewer-2", "reviewer-1"}); !ok || n != github.MaxApprovers-1 {
		t.Errorf("besides the opener: got %d, %v; want %d", n, ok, github.MaxApprovers-1)
	}
	if calls != 1 {
		t.Errorf("read %d times; want 1 (same reviewer accounts in another order and case)", calls)
	}
	s.approverLogins(context.Background(), "o/r", []string{"reviewer-1"})
	if calls != 2 {
		t.Errorf("read %d times; want 2 (reviewer accounts changed)", calls)
	}
}

func TestApproversCacheExpires(t *testing.T) {
	t.Parallel()

	calls := 0
	s := approversServer([]string{"ann", "bob"}, nil, &calls)
	now := time.Date(2026, 11, 8, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	ctx := context.Background()
	s.approverLogins(ctx, "o/r", nil)
	now = now.Add(approversTTL - time.Second)
	s.approverLogins(ctx, "o/r", nil)
	if calls != 1 {
		t.Fatalf("read %d times before 15 minutes; want 1", calls)
	}
	now = now.Add(time.Second)
	s.approverLogins(ctx, "o/r", nil)
	if calls != 2 {
		t.Errorf("read %d times at 15 minutes; want 2 (expired)", calls)
	}
}

// One organization filling the cache gives up its own oldest counts, never
// another organization's.
func TestApproversCacheEvictsPerOrganization(t *testing.T) {
	t.Parallel()

	calls := 0
	s := approversServer([]string{"ann"}, nil, &calls)
	ctx := context.Background()
	s.approverLogins(ctx, "small/app", nil)
	for i := 0; i < approversMax+5; i++ {
		s.approverLogins(ctx, fmt.Sprintf("big/r%d", i), nil)
	}
	if n := s.approvers.Len(); n > approversMax {
		t.Fatalf("kept %d; want at most %d", n, approversMax)
	}
	before := calls
	s.approverLogins(ctx, "small/app", nil)
	if calls != before {
		t.Error("the other organization's count was read again after big filled the cache")
	}
	s.approverLogins(ctx, "big/r0", nil)
	if calls != before+1 {
		t.Error("big/r0, its oldest, was still cached")
	}
}
