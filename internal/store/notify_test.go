package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/notify"
	"github.com/mergepace/mergepace/internal/notify/notifytest"
)

// #858: the database's notifications, follows and views behave as every
// notify.Store must (notifytest), so they survive a restart with the same
// limits.
func TestNotifyStore(t *testing.T) {
	t.Parallel()

	notifytest.Run(t, func(t *testing.T) notify.Store { return testDB(t) })
}

// #858: the 50-follow cap holds when many follows arrive at once (two server
// copies), and long text is cut to what the table keeps.
func TestNotifyFollowCapAtOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := notifytest.T0
	errs := make(chan error, notify.MaxFollows+10)
	for pr := 1; pr <= notify.MaxFollows+10; pr++ {
		go func(pr int) {
			errs <- db.AddFollow(ctx, notify.Follow{Person: 9, Login: "p", Repo: "acme/app", PR: pr, Since: now, Ends: now.Add(notify.FollowFor)}, now)
		}(pr)
	}
	refused := 0
	for range notify.MaxFollows + 10 {
		if err := <-errs; err == notify.ErrTooManyFollows {
			refused++
		} else if err != nil {
			t.Fatal(err)
		}
	}
	fs, err := db.Follows(ctx, 9, now)
	if err != nil || len(fs) != notify.MaxFollows || refused != 10 {
		t.Fatalf("%d follows, %d refused, %v", len(fs), refused, err)
	}
	long := strings.Repeat("é", notifyTextMax)
	if _, err := db.AddItems(ctx, []notify.Item{{Person: 9, Repo: "acme/app", Kind: "x", Text: long, Key: strings.Repeat("k", 300), At: now}}); err != nil {
		t.Fatal(err)
	}
	items, _ := db.Items(ctx, 9, time.Time{}, 1)
	if len(items) != 1 || len(items[0].Text) > notifyTextMax || len(items[0].Key) != notifyKeyMax {
		t.Fatalf("kept %d bytes of text and %d of key", len(items[0].Text), len(items[0].Key))
	}
}
