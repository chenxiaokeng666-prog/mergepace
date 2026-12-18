package web

// Stuck's line for a pull request whose failed CI isn't its own (#6258): it
// reads the dispatcher's hold (#6201), saved facts only, no read of the code
// host.

import (
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// notMineReasons maps route.NotMine's reasons to Stuck's.
var notMineReasons = map[route.NotMineReason]string{
	route.NotMineMainBroken: stuck.NotMineMain,
	route.NotMineShared:     stuck.NotMineShared,
	route.NotMineFlaky:      stuck.NotMineFlaky,
	route.NotMineUnfinished: stuck.NotMineUnfinished,
}

// notMineHold says whether h is the dispatcher's hold for a pull request
// whose failure isn't its own (decide_notmine.go: a waiting hold with the
// pull request and route.NotMine's words), and as what. Anything else,
// including words it doesn't know, is not one (fail closed).
func notMineHold(h dispatch.HeldReason) (stuck.NotMineFailure, bool) {
	if h.Code != dispatch.HeldWaiting || h.PR <= 0 {
		return stuck.NotMineFailure{}, false
	}
	reason, ok := notMineReasons[route.NotMineReason(h.Why)]
	if !ok {
		return stuck.NotMineFailure{}, false
	}
	return stuck.NotMineFailure{PR: h.PR, Reason: reason, Why: h.Why, Since: h.Since}, true
}
