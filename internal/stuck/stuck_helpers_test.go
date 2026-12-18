package stuck

import (
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

var now = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

const tick = time.Minute

func at(d time.Duration) time.Time { return now.Add(-d) }

// waitingReview is a pull request whose tests passed d ago and which needs a
// reviewer agent; a reviewer was started for it.
func waitingReview(d time.Duration) PR {
	return PR{Number: 12, HeadPushed: at(d + time.Hour), Tests: TestsPassing, TestsSince: at(d), Needs: NeedsReviewer, ReviewerOn: true}
}

// notStarted is waitingReview with no reviewer started or handed it.
func notStarted(d time.Duration) PR {
	p := waitingReview(d)
	p.ReviewerOn = false
	return p
}

// recent is a merge event a minute ago, so "nothing merged" stays quiet.
var recent = []events.Event{{At: at(tick), Repo: "o/r", Kind: events.PRMerged, PR: 1}}

func kindsOf(items []Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Kind)
	}
	return out
}

const ghBilling = "on Forge-hosted runners check Settings → Billing (payments and the spending limit)"

func heldPR(n int, behind string, ago time.Duration, now time.Time) PR {
	return PR{Number: n, MergeAllowed: true, AllowedSince: now.Add(-ago), HeadPushed: now.Add(-ago - time.Hour),
		HoldWhy: "Held back behind " + behind + ".", HoldFix: "Merge " + behind + " first.", HoldSince: now.Add(-ago), HeldBehind: behind}
}

func approvedItems(items []Item) []Item {
	var out []Item
	for _, it := range items {
		if it.Kind == ApprovedNotMerged {
			out = append(out, it)
		}
	}
	return out
}
