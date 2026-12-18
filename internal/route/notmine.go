package route

// notMineOtherPRs is how many other open pull requests must fail the same
// test (in the last 24 hours) before the failure counts as shared, when the
// repository doesn't say (ci.not_mine_other_prs, #6266).
const notMineOtherPRs = 3

// NotMineReason says why a pull request's failed CI isn't its own fault.
type NotMineReason string

const (
	// NotMineNone: this pull request's failure, or it can't be told.
	NotMineNone NotMineReason = ""
	// NotMineMainBroken: every failed test fails on the default branch.
	NotMineMainBroken NotMineReason = "Fails because main is broken: waits for the fix"
	// NotMineShared: every failed test fails on other open pull requests.
	NotMineShared NotMineReason = "Fails on other pull requests too: waits for the shared fix"
	// NotMineFlaky: every failed test is on the known-flaky list.
	NotMineFlaky NotMineReason = "Known flaky test: re-run"
	// NotMineUnfinished: the run was cancelled, lost its runner or never started.
	NotMineUnfinished NotMineReason = "CI didn't finish: re-run"
)

// NotMineFacts is everything NotMine decides from. It is all saved facts
// handed in: NotMine reads nothing. A nil map or false Read for a fact means
// it wasn't read, which never counts as "not mine".
type NotMineFacts struct {
	// FailedTests are the failed run's failed test names.
	FailedTests []string
	// Unfinished: the run was cancelled, lost its runner or never started.
	Unfinished bool

	// MainRead says MainFailing was read; MainFailing are the tests failing
	// on the default branch's newest commit.
	MainRead    bool
	MainFailing map[string]bool

	// OthersRead says OtherPRs was read; OtherPRs counts, per test, the
	// other open pull requests whose newest head failed it in the last 24 hours.
	OthersRead bool
	OtherPRs   map[string]int

	// OtherPRsNeeded is how many other pull requests make a failure shared
	// (ci.not_mine_other_prs). 0, or a value below 2, means 3.
	OtherPRsNeeded int

	// FlakyRead says Flaky was read; Flaky is the known-flaky list.
	FlakyRead bool
	Flaky     map[string]bool
}

// NotMine answers whether a pull request's CI failure isn't its own, and
// why. It fails closed: with no failed test names, an unread fact, or any
// failed test not covered, it answers NotMineNone (this pull request's).
func NotMine(f NotMineFacts) NotMineReason {
	if f.Unfinished {
		return NotMineUnfinished
	}
	if len(f.FailedTests) == 0 {
		return NotMineNone
	}
	all := func(ok func(string) bool) bool {
		for _, t := range f.FailedTests {
			if t == "" || !ok(t) {
				return false
			}
		}
		return true
	}
	need := f.OtherPRsNeeded
	if need < 2 {
		need = notMineOtherPRs
	}
	switch {
	case f.MainRead && all(func(t string) bool { return f.MainFailing[t] }):
		return NotMineMainBroken
	case f.OthersRead && all(func(t string) bool { return f.OtherPRs[t] >= need }):
		return NotMineShared
	case f.FlakyRead && all(func(t string) bool { return f.Flaky[t] }):
		return NotMineFlaky
	}
	return NotMineNone
}
