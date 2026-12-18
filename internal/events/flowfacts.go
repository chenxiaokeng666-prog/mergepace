package events

// The facts the flow suggestions read (docs/design/stats/README.md, "Flow
// suggestions (amendment, 2026-12-12)", rules 20 to 27; #6464). Each is
// recorded once, when it happens, and saved: the daily roll-up
// (stats.FlowDays) reads them back, never the code host. All are stats only.

import (
	"strconv"
	"strings"
	"time"
)

// Kinds of the flow facts.
const (
	// FolderWait: the merge gate's fresh-base rule held an approved or
	// tested pull request because another pull request in the same folder
	// goes first, or stopped holding it. PR is the pull request held.
	// Detail is FolderWaitDetail: "<head12> <other> <folder> on|off".
	// The folder is a repository-relative folder, or "-" for the whole
	// repository. The wait is a detail of the pull request's merge or
	// tests part: the parts table keeps one part at a time.
	FolderWait = "folder_wait"
	// TrainFormed: Mergepace built a merge train and its CI tests the
	// pull requests together. Detail is "<train number> <pull requests>".
	TrainFormed = "train_formed"
	// TrainSkipped: a pull request could have joined a merge train, or
	// two or more were ready, and no train formed. Detail is the reason
	// code (TrainSkipCodes), recorded at most once per code and hour.
	TrainSkipped = "train_skipped"
	// Deployed: the default branch's newest commit was deployed (the
	// deploy fact, internal/deploy). Detail is the commit (12
	// characters); At is when the deploy was made.
	Deployed = "deployed"
	// TestQueued: a test run's first job started. Detail is
	// TestQueuedDetail: "<run id> <attempt> <seconds>", the seconds the job
	// waited for a test machine (from its creation to its start). At is
	// when it started. PR is 0: job events don't name the pull request.
	TestQueued = "test_queued"
)

// Reason codes of a train_skipped event. Anything else reads as
// TrainSkipUnknown.
const (
	// TrainSkipCI: CI doesn't run on train branches, or that isn't known.
	TrainSkipCI = "ci"
	// TrainSkipUpToDate: the code host wants branches up to date before
	// merging, or that isn't known.
	TrainSkipUpToDate = "up_to_date"
	// TrainSkipHost: the code host can't build a train's branch.
	TrainSkipHost = "host"
	// TrainSkipUnread: the base branch or the repository couldn't be read.
	TrainSkipUnread = "unread"
	// TrainSkipNotBuilt: the train's branch couldn't be built.
	TrainSkipNotBuilt = "not_built"
	// TrainSkipUnsaved: the train couldn't be saved, so it ended.
	TrainSkipUnsaved = "unsaved"
	// TrainSkipUnknown: none of the above.
	TrainSkipUnknown = "unknown"
)

// TrainSkipCodes lists the reason codes a train_skipped event may carry.
func TrainSkipCodes() []string {
	return []string{TrainSkipCI, TrainSkipUpToDate, TrainSkipHost, TrainSkipUnread, TrainSkipNotBuilt, TrainSkipUnsaved, TrainSkipUnknown}
}

// TrainSkipCode is code when it is one of TrainSkipCodes, else
// TrainSkipUnknown.
func TrainSkipCode(code string) string {
	for _, c := range TrainSkipCodes() {
		if code == c {
			return c
		}
	}
	return TrainSkipUnknown
}

// TrainSkipHour is the hour a train_skipped event at at is counted in: one
// event per code and hour, however many checks found the train off.
func TrainSkipHour(at time.Time) time.Time { return at.UTC().Truncate(time.Hour) }

// wholeRepo is the folder of a wait over the whole repository.
const wholeRepo = "-"

// head12 is a commit cut to 12 characters, "-" when empty or not a plain
// word.
func head12(sha string) string {
	sha = strings.TrimSpace(sha)
	if sha == "" || strings.ContainsAny(sha, " \t\n") {
		return "-"
	}
	if len(sha) > 12 {
		sha = sha[:12]
	}
	return sha
}

// WaitFolder is the folder a folder_wait names: the first of folders that
// is a plain repository-relative path (SafeRepoFile), else "-" (the whole
// repository, or none that can be named).
func WaitFolder(folders []string, all bool) string {
	if all {
		return wholeRepo
	}
	for _, f := range folders {
		if f = SafeRepoFile(strings.Trim(f, "/")); f != "" {
			return f
		}
	}
	return wholeRepo
}

// FolderWaitDetail is a folder_wait event's Detail: the head held, the pull
// request ahead of it, the folder (WaitFolder) and whether the wait starts
// (on) or ends.
func FolderWaitDetail(head string, other int, folder string, on bool) string {
	if f := SafeRepoFile(folder); f != "" {
		folder = f
	} else {
		folder = wholeRepo
	}
	state := "off"
	if on {
		state = "on"
	}
	return head12(head) + " " + strconv.Itoa(max(other, 0)) + " " + folder + " " + state
}

// ParseFolderWait reads FolderWaitDetail back; ok is false for a Detail
// that isn't one.
func ParseFolderWait(detail string) (head string, other int, folder string, on, ok bool) {
	f := strings.Fields(detail)
	if len(f) != 4 || (f[3] != "on" && f[3] != "off") {
		return "", 0, "", false, false
	}
	n, err := strconv.Atoi(f[1])
	if err != nil || n < 0 {
		return "", 0, "", false, false
	}
	return f[0], n, f[2], f[3] == "on", true
}

// TrainFormedDetail is a train_formed event's Detail.
func TrainFormedDetail(n, pulls int) string {
	return strconv.Itoa(max(n, 0)) + " " + strconv.Itoa(max(pulls, 0))
}

// ParseTrainFormed reads TrainFormedDetail back.
func ParseTrainFormed(detail string) (n, pulls int, ok bool) {
	f := strings.Fields(detail)
	if len(f) != 2 {
		return 0, 0, false
	}
	n, err1 := strconv.Atoi(f[0])
	pulls, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || n < 0 || pulls < 0 {
		return 0, 0, false
	}
	return n, pulls, true
}

// DeployedDetail is a deployed event's Detail: the commit, 12 characters.
func DeployedDetail(commit string) string { return head12(commit) }

// TestQueuedDetail is a test_queued event's Detail: the run, its attempt
// and the whole seconds its first job waited (below 0 counts as 0).
func TestQueuedDetail(run int64, attempt int, waited time.Duration) string {
	return strconv.FormatInt(max(run, 0), 10) + " " + strconv.Itoa(max(attempt, 1)) + " " + strconv.FormatInt(int64(max(waited, 0)/time.Second), 10)
}

// ParseTestQueued reads TestQueuedDetail back.
func ParseTestQueued(detail string) (run int64, attempt int, waited time.Duration, ok bool) {
	f := strings.Fields(detail)
	if len(f) != 3 {
		return 0, 0, 0, false
	}
	run, err1 := strconv.ParseInt(f[0], 10, 64)
	attempt, err2 := strconv.Atoi(f[1])
	secs, err3 := strconv.ParseInt(f[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || run <= 0 || attempt < 1 || secs < 0 {
		return 0, 0, 0, false
	}
	return run, attempt, time.Duration(secs) * time.Second, true
}
