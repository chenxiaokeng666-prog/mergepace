package stats

import (
	"testing"
	"time"
)

// Every rule and sentence variant has a kind (the design's table) and one
// action: a page to open, or "not available", never a bare sentence.
func TestSuggestKindsAndActions(t *testing.T) {
	t.Parallel()

	reviewer := SuggestInput{
		ReviewerWaits: Wait{Times: 5, Total: 200 * mins, Longest: 90 * mins},
		ReviewerRuns:  8, ReviewerGap: 60 * mins,
		ReviewerLauncherWorks: true, ReviewerAgent: "reviewer",
	}
	with := func(base SuggestInput, edit func(*SuggestInput)) SuggestInput { edit(&base); return base }
	builder := func(started bool, answers map[string]int) SuggestInput {
		return SuggestInput{Agents: []AgentRuns{{Name: "builder-b", Runs: 8, Idle: 6, StartedByMergepace: started, Answers: answers}}}
	}
	cases := []struct {
		name   string
		in     SuggestInput
		id     string
		kind   Kind
		action Action
	}{
		{"main_breaks, check not required", SuggestInput{MainTotals: MainTotals{Merges: 1, RedAfterMerge: time.Hour}}, SuggestMainBreaks, KindAsk, ActionOpen},
		{"main_breaks, check required", SuggestInput{CheckRequired: true, MainTotals: MainTotals{Merges: 1, RedAfterMerge: time.Hour}}, SuggestMainBreaks, KindAsk, ActionHost},
		{"reviewer_wait, no launcher", with(reviewer, func(in *SuggestInput) { in.ReviewerLauncherWorks = false }), SuggestReviewerWait, KindAsk, ActionOpen},
		{"reviewer_wait, no launcher and no agent name", with(reviewer, func(in *SuggestInput) { in.ReviewerLauncherWorks, in.ReviewerAgent = false, "" }), SuggestReviewerWait, KindAsk, ActionUnavailable},
		{"reviewer_wait, budget", with(reviewer, func(in *SuggestInput) { in.StartsHeldBudget = 6 }), SuggestReviewerWait, KindAsk, ActionOpen},
		{"reviewer_wait, hourly limit", with(reviewer, func(in *SuggestInput) { in.StartsHeldLimit = 6 }), SuggestReviewerWait, KindAsk, ActionOpen},
		{"reviewer_wait, Mergepace starts it", reviewer, SuggestReviewerWait, KindDone, ActionNone},
		{"people_wait", SuggestInput{PeopleWaits: map[string]Wait{LineDefault: {Times: 3, Total: 9 * hrs, Longest: 4 * hrs}}}, SuggestPeopleWait, KindAsk, ActionOpen},
		{"merge_wait, no launcher", SuggestInput{MergeWaits: Wait{Times: 5, Total: 5 * hrs}, BuilderAgent: "builder"}, SuggestMergeWait, KindAsk, ActionOpen},
		{"merge_wait, no launcher and no agent name", SuggestInput{MergeWaits: Wait{Times: 5, Total: 5 * hrs}}, SuggestMergeWait, KindAsk, ActionUnavailable},
		{"merge_wait, launcher works", SuggestInput{MergeWaits: Wait{Times: 5, Total: 5 * hrs}, BuilderLauncherWorks: true}, SuggestMergeWait, KindAsk, ActionOpen},
		{"tests_wait, stopped often", SuggestInput{CommitsWithResults: 10, TestWaitUsual: 12 * mins, TestRuns: 30, TestRunsStopped: 9}, SuggestTestsWait, KindAsk, ActionPullRequest},
		{"tests_wait, big share", SuggestInput{CommitsWithResults: 10, TestWaitUsual: 12 * mins, TestsWaited: 4 * hrs, AllWaited: 10 * hrs}, SuggestTestsWait, KindAsk, ActionHost},
		{"tests_fail", SuggestInput{CommitsWithResults: 10, CommitsFailed: 4}, SuggestTestsFail, KindAsk, ActionOpen},
		{"changes_asked", SuggestInput{PullsReviewed: 5, PullsChangesAsked: 3}, SuggestChangesAsked, KindAsk, ActionOpen},
		{"idle_runs, builder Mergepace starts", builder(true, map[string]int{AnswerNoFreeTask: 5}), SuggestIdleRuns, KindDone, ActionNone},
		{"idle_runs, builder not started", builder(false, map[string]int{AnswerNoFreeTask: 5}), SuggestIdleRuns, KindAsk, ActionOpen},
		{"idle_runs, files in use", builder(false, map[string]int{AnswerFilesInUse: 5}), SuggestIdleRuns, KindAsk, ActionUnavailable},
		{"idle_runs, reviewer not started", SuggestInput{Agents: []AgentRuns{{Name: "reviewer", Reviewer: true, Runs: 6, Idle: 5}}}, SuggestIdleRuns, KindAsk, ActionOpen},
		{"file_clash, other file", SuggestInput{Files: []FileUse{{Path: "api/openapi.yaml", MostAtOnce: 6, TasksWaited: 3, Waited: hrs}}}, SuggestFileClash, KindAuto, ActionOpen},
		{"file_clash, package manager file", SuggestInput{Files: []FileUse{{Path: "go.sum", MostAtOnce: 4}}}, SuggestFileClash, KindAsk, ActionOpen},
		{"waits_on_task, task", SuggestInput{Blockers: []Blocker{{Ref: "#44", Tasks: []BlockedTask{{"#1", hrs}, {"#2", hrs}, {"#3", hrs}}}}}, SuggestWaitsOnTask, KindAuto, ActionHost},
		{"waits_on_task, pull request", SuggestInput{Blockers: []Blocker{{Ref: "#44", IsPull: true, Tasks: []BlockedTask{{"#1", hrs}, {"#2", hrs}, {"#3", hrs}}}}}, SuggestWaitsOnTask, KindAuto, ActionHost},
		{"tasks_dropped, ran out", SuggestInput{TasksTaken: 14, TasksRanOut: 5, ClaimLength: 2 * hrs}, SuggestTasksDropped, KindAsk, ActionOpen},
		{"tasks_dropped, given back", SuggestInput{TasksTaken: 14, TasksGivenBack: 5}, SuggestTasksDropped, KindAsk, ActionOpen},
		{"flaky_test", SuggestInput{Flaky: []FlakyTest{{Name: "TestX", Commits: 3, Main: 3, Held: hrs}}}, SuggestFlakyTest, KindAsk, ActionDoc},
		{"room_for_more", SuggestInput{
			AgentWaits: Wait{Times: 5, Total: 10 * hrs}, MergeUsual: 20 * mins, MostAgentsToday: 2,
			NoTaskAnswers: map[string]int{AnswerPaceReached: 4},
		}, SuggestRoomForMore, KindAsk, ActionOpen},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			s := only(t, c.in, c.id)
			if s.Kind != c.kind {
				t.Errorf("kind = %q, want %q", s.Kind, c.kind)
			}
			if got := s.Action(); got != c.action {
				t.Errorf("action = %q, want %q", got, c.action)
			}
		})
	}
}

// Until the worker applies them, a screen shows an auto suggestion as one a
// person decides, with its page; and a "done" one has no action.
func TestShownKindUntilAutoApplies(t *testing.T) {
	t.Parallel()

	if AutoApplies {
		t.Skip("auto suggestions are applied; the screens show them as they are")
	}
	s := Suggestion{Kind: KindAuto, Anchor: AnchorHot}
	if s.ShownKind() != KindAsk || s.Action() != ActionOpen {
		t.Errorf("auto shown as %q with action %q, want ask with open", s.ShownKind(), s.Action())
	}
	if d := (Suggestion{Kind: KindDone, Anchor: AnchorPace}); d.ShownKind() != KindDone || d.Action() != ActionNone {
		t.Errorf("done shown as %q with action %q", d.ShownKind(), d.Action())
	}
	if u := (Suggestion{Kind: KindAsk}); u.Action() != ActionUnavailable {
		t.Errorf("ask with no page: action %q, want unavailable", u.Action())
	}
}
