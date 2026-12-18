package web

// GET /api/v1/alerts?repo= (docs/design/usage/README.md, "Alerts" and "Who
// sees usage"; #318): a repository's alerts, so an existing daily summary
// can include them. Mergepace sends no email or chat message itself. The
// alerts are decided by usage.Alerts from what the database holds; this
// file only reads it and decides who sees the usage alerts.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/proposals"
	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/usage"
)

// AlertStore reads what the alerts are made from. *store.DB is one.
type AlertStore interface {
	UsageDays(ctx context.Context, repos []string, from, to time.Time) ([]store.UsageDay, error)
	UsageRuns(ctx context.Context, repos []string, from, to time.Time) ([]store.UsageRun, error)
	StatsEventsBetween(ctx context.Context, repo string, from, to time.Time, prs []int, tasks []string) ([]stats.Event, error)
}

// alertRunStore reads what one run used and reserved, and its reports
// (for the report over a shared budget's cap). *store.DB is one; without
// it, the runaway alerts that need them aren't made, and "runs" is unread.
type alertRunStore interface {
	RunUsed(ctx context.Context, repo, start string, c *store.BudgetCount) (store.RunUsed, error)
	StartReports(ctx context.Context, repo, startID string) ([]store.UsageReport, error)
}

const (
	// alertRunsRead caps the runs read one by one for their usage and
	// reservations: the newest first.
	alertRunsRead = 50
	// alertRunDays is how many days back the runs are read: a run's alert
	// lasts a day after its last call, and a start's calls end within a
	// few hours of it.
	alertRunDays = 2
	// alertsRead bounds the whole read, so a slow database doesn't hold
	// the call.
	alertsRead = 10 * time.Second
)

// The parts of an answer that can be unread.
const (
	alertPartUsage  = "usage"  // the usage by day: no spike alert
	alertPartRuns   = "runs"   // the runs: no runaway alert
	alertPartEvents = "events" // the events: no same-failure or given-back alert
	alertPartRounds = "rounds" // the review rounds or the tasks: no review-rounds alert
)

const (
	msgAlertsNoDatabase = "Alerts need a database. Whoever runs this server sets DATABASE_URL."
	msgAlertsUnread     = "Part of the alerts couldn't be read just now (see unread): try again in a minute."
)

// alertsAnswer is GET /api/v1/alerts's answer.
type alertsAnswer struct {
	Repo   string        `json:"repo"`
	Alerts []usage.Alert `json:"alerts"`
	// UsageHidden: the caller may not see usage, so the alerts about usage
	// are left out; Note says so.
	UsageHidden bool `json:"usage_hidden,omitempty"`
	// Unread names the parts that couldn't be read: their alerts are
	// missing, not absent. Note says what to do.
	Unread []string `json:"unread,omitempty"`
	Note   string   `json:"note,omitempty"`
}

// apiSeesUsage says whether the API caller on r may see usage on any
// repository, public ones included ("Who sees usage": write access): with
// sign-in off, whoever runs the server; the server-wide access key; a key
// whose maker's write access the API checked for this call (Server.auth).
// Anyone else (a CI job's start key, which has no maker, or a key whose
// maker can't be checked here) isn't shown usage, even on a private
// repository: whether it is private isn't known without asking the code
// host, and a repository not known to be private counts as public (fail
// closed).
func (s *Server) apiSeesUsage(r *http.Request) bool {
	if s.Auth == nil {
		return true
	}
	c, ok := keyClaims(r)
	if !ok {
		return apiHolder(r) == "shared"
	}
	return s.makerChecked(c.By, c.ID)
}

func (s *Server) apiAlerts(w http.ResponseWriter, r *http.Request) {
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	if !validRepo(repo) {
		writeErr(w, http.StatusUnprocessableEntity, `"repo" must be owner/name, for example ?repo=acme/app.`)
		return
	}
	if !inScope(w, r, repo) {
		return
	}
	x, ok := s.Usage.(AlertStore)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, msgAlertsNoDatabase)
		return
	}
	seeUsage := s.apiSeesUsage(r)
	ctx, cancel := context.WithTimeout(r.Context(), alertsRead)
	defer cancel()
	now := s.Now()
	n, unread := s.alertNumbers(ctx, x, repo, seeUsage, now)
	a := alertsAnswer{Repo: repo, Alerts: []usage.Alert{}, Unread: unread}
	for _, al := range usage.Alerts(n, now) {
		if usage.AboutUsage(al.Kind) && !seeUsage {
			continue
		}
		a.Alerts = append(a.Alerts, al)
	}
	if !seeUsage {
		a.UsageHidden, a.Note = true, msgUsageHidden
	}
	if len(unread) > 0 {
		a.Note = strings.TrimSpace(a.Note + " " + msgAlertsUnread)
	}
	writeJSON(w, http.StatusOK, a)
}

// alertNumbers reads repo's numbers for usage.Alerts as of now: the usage
// by day and the runs only when seeUsage (nothing about usage is read for
// a caller who may not see it). unread names the parts that couldn't be
// read.
func (s *Server) alertNumbers(ctx context.Context, x AlertStore, repo string, seeUsage bool, now time.Time) (usage.AlertNumbers, []string) {
	var n usage.AlertNumbers
	var unread []string
	today := now.UTC().Truncate(24 * time.Hour)
	if seeUsage {
		days, err := x.UsageDays(ctx, []string{repo}, today.AddDate(0, 0, -(usage.SpikeDays+1)), today)
		if err != nil {
			s.Log.Warn("alerts: reading the usage by day", "repo", repo, "err", err)
			unread = append(unread, alertPartUsage)
		}
		for _, d := range days {
			du := usage.DayUsage{Day: d.Day, Reported: d.RunsReported > 0}
			if d.Usage != nil {
				du.Usage = *d.Usage
			}
			n.Days = append(n.Days, du)
		}
		runs, err := s.alertRuns(ctx, x, repo, today)
		if err != nil {
			s.Log.Warn("alerts: reading the runs", "repo", repo, "err", err)
			unread = append(unread, alertPartRuns)
		}
		n.Runs = runs
	}
	got, err := x.StatsEventsBetween(ctx, repo, now.Add(-usage.AlertLookback), now.Add(time.Nanosecond), nil, nil)
	if err != nil {
		s.Log.Warn("alerts: reading the events", "repo", repo, "err", err)
		unread = append(unread, alertPartEvents)
	}
	for _, e := range got {
		n.Events = append(n.Events, e.Event)
	}
	aside, err := s.setAsideTasks(ctx, repo)
	if err != nil {
		s.Log.Warn("alerts: reading the tasks set aside", "repo", repo, "err", err)
		unread = append(unread, alertPartRounds)
	}
	n.SetAside = aside
	return n, unread
}

// setAsideTasks are repo's ready tasks set aside after "Most review
// rounds" (#316), at most usage.AlertRunsListed of them, the newest first;
// none on a server that counts no rounds. A task no longer ready (done or
// closed) is left out, so its alert goes away. An error leaves them all
// out: no alert is made from half the facts.
func (s *Server) setAsideTasks(ctx context.Context, repo string) ([]usage.SetAsideTask, error) {
	list, err := s.setAsideStates(ctx, repo)
	if err != nil {
		return nil, err
	}
	s.agreeDueSplits(ctx, repo, list)
	var out []usage.SetAsideTask
	for _, t := range list {
		if len(out) < usage.AlertRunsListed {
			out = append(out, usage.SetAsideTask{Task: t.Task, Rounds: t.Rounds, Since: t.Last})
		}
	}
	return out, nil
}

// agreeDueSplits agrees repo's splits nobody answered for 24 hours (agreeDue)
// while the alerts read the tasks set aside (aside), so a repository nobody
// opens and no planner visits still gets them agreed. It reads only the
// saved proposals, nothing from the git host, and does nothing when there is
// no task set aside, no proposals kept, or they can't be read.
func (s *Server) agreeDueSplits(ctx context.Context, repo string, aside []store.TaskRoundState) {
	if len(aside) == 0 || s.Proposals == nil || s.Proposals.Store == nil {
		return
	}
	list, err := s.Proposals.New(ctx, strings.ToLower(repo))
	if err != nil {
		s.Log.Warn("alerts: reading the splits", "repo", repo, "err", err)
		return
	}
	if slices.ContainsFunc(list, func(p proposals.Proposal) bool { return p.Due(s.now()) }) {
		s.agreeDue(ctx, repo, list, aside)
	}
}

// setAsideStates are repo's ready tasks set aside after "Most review
// rounds", with their rounds, the newest first, at most maxSetAsideRead
// read; none on a server that counts no rounds. The alerts and a planner's
// start_info and splits read them here.
func (s *Server) setAsideStates(ctx context.Context, repo string) ([]store.TaskRoundState, error) {
	if s.TaskRounds == nil || s.Router == nil {
		return nil, nil
	}
	lim, err := s.TaskLimits(ctx, repo)
	if err != nil {
		return nil, err
	}
	list, err := s.TaskRounds.TasksSetAside(ctx, repo, lim.ReviewRounds, maxSetAsideRead)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	ready, err := s.Router.ReadyRefs(ctx, repo)
	if err != nil {
		return nil, err
	}
	var out []store.TaskRoundState
	for _, t := range list {
		if ready[t.Task] {
			out = append(out, t)
		}
	}
	return out, nil
}

// maxSetAsideRead caps the tasks set aside read for the alerts: the newest
// first, done ones among them.
const maxSetAsideRead = 200

// alertRuns reads repo's start runs of the last alertRunDays days, the
// newest alertRunsRead of them with what each used and reserved and its
// limits. An error leaves out every run: a runaway alert is never made
// from half the facts.
func (s *Server) alertRuns(ctx context.Context, x AlertStore, repo string, today time.Time) ([]usage.RunNumbers, error) {
	rs, ok := s.Usage.(alertRunStore)
	if !ok {
		return nil, errNoRunStore
	}
	list, err := x.UsageRuns(ctx, []string{repo}, today.AddDate(0, 0, -alertRunDays), today)
	if err != nil {
		return nil, err
	}
	// Only starts: a visit (a session Mergepace didn't start) has no
	// per-run limits or reservations, and its length is a person's.
	list = slices.DeleteFunc(list, func(u store.UsageRun) bool {
		_, _, start := launcher.StartIDFromAgent("x-" + u.Run)
		return !start
	})
	sort.SliceStable(list, func(i, j int) bool { return list[i].Started.After(list[j].Started) })
	if len(list) > alertRunsRead {
		list = list[:alertRunsRead]
	}
	count, err := s.budgetCount(ctx, repo)
	if err != nil {
		return nil, err
	}
	shared := false
	for _, l := range count.Levels {
		if l.Kind != store.BudgetRepo {
			shared = true
		}
	}
	out := make([]usage.RunNumbers, 0, len(list))
	for _, u := range list {
		rn := usage.RunNumbers{ID: u.Run, Started: u.Started, Ended: u.Ended}
		if u.Usage != nil {
			used, err := rs.RunUsed(ctx, repo, u.Run, count)
			if err != nil {
				return nil, err
			}
			role := used.Role
			if role == "" {
				role = u.Role
			}
			rn.Known, rn.Used, rn.Reserved, rn.Limit = true, used.Used, used.Reserved, count.RunLimits[role]
			if shared {
				rn.SharedCap = usage.RunCap(count.RunLimits[role], count.TwiceReserved, used.Reserved)
			}
			if rn.SharedCap > 0 && rn.SharedCap != usage.NoCap && rn.Used > rn.SharedCap {
				if rn.Report, err = s.largestReport(ctx, rs, repo, u.Run); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, rn)
	}
	return out, nil
}

// largestReport is the stored ID of the report with the most usage among
// start's reports (each is the run's total so far), 0 for none.
func (s *Server) largestReport(ctx context.Context, rs alertRunStore, repo, start string) (int64, error) {
	reps, err := rs.StartReports(ctx, repo, start)
	if err != nil {
		return 0, err
	}
	var id int64
	most := -1.0
	for _, r := range reps {
		if u := usage.Usage(r.Report, usage.WeightsFor(r.Source, s.Config)); u > most {
			id, most = r.ID, u
		}
	}
	return id, nil
}

// errNoRunStore: the usage store can't read runs one by one.
var errNoRunStore = errors.New("the usage store can't read what a run used")
