package web

// The first run (docs/design/ui, "Setup in the fewest steps, and the same
// everywhere", section 1; #651): one guided flow from sign-in to an agent
// working on a first task.
//
//  1. Where's the code? Install Mergepace on GitHub; GitHub's Setup URL
//     comes back to GET /installed, which forgets the person's cached
//     repository list so the new repository shows at once.
//  2. Where's the work? GitHub issues with the task label. Creating the
//     label is switched on by one pre-filled .mergepace.yml change
//     (tasks.create_label: true); Mergepace writes nothing before it lands,
//     then creates the label itself (labelFromFile).
//  3. Add an agent: the Agents screen's one line.
//  4. Check it works: waits for the agent to connect, offers "Write a
//     first task" (GitHub's new-issue page, filled in), waits until it is
//     taken, then opens the Overview. In Watch only nothing is handed out,
//     so it waits until Mergepace records that it would have given a task
//     to a builder; the Overview then shows the Report's "Turn on".
//
// A repository new to Mergepace starts in Watch only: step 1, seeing it
// installed, saves that mode when it has no saved settings and no events
// (startWatching, trust design section 1).
//
// Every step's state comes from facts Mergepace already holds (the
// person's repositories, the Setup checks, the events log, the saved
// access keys and launchers), so nothing is stored for it: leaving halfway
// keeps what's done. A first run seen done stays done while this server
// copy runs (labelTried.finished). The home page shows it
// until all four are done; the repository's Setup tab shows it at any time
// (GET /start and Help send people there). Each step is recorded once as an onboarding_step event, for the
// Report's time to first merge. "Your team" and "New project" come with
// #1044.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/listcache"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/setupcheck"
)

// The first run's steps, in order (firstStep.ID).
const (
	stepCode  = "code"
	stepWork  = "work"
	stepAgent = "agent"
	stepCheck = "check"
)

// The guide's page for each step.
var firstRunGuide = map[string]string{
	stepCode:  "/docs/getting-started#2-install-the-app-on-a-repository",
	stepWork:  "/docs/getting-started#3-check-setup",
	stepAgent: "/docs/getting-started#5-add-an-agent",
	stepCheck: "/docs/getting-started#7-watch-it-go-through",
}

// How often the page checks again while it waits: for the organization's
// owner to accept the install, and for an agent (or the label).
const (
	firstRunPollOwner = 30 * time.Second
	firstRunPollWork  = 15 * time.Second
	firstRunPollAgent = 5 * time.Second
)

// firstRunHeadFresh is how long the default branch's head read for step
// 2 is reused: under firstRunPollWork, so each check of the open page
// still sees a change that landed, while Overview, Agents, Setup and home
// viewed in between cost no read of their own.
const firstRunHeadFresh = 10 * time.Second

// labelRetry is how long labelFromFile waits before trying a repository
// again after creating its label failed; labelTriedMax bounds the
// repositories remembered.
const (
	labelRetry    = time.Minute
	labelTriedMax = 10000
	// labelMade is how long a label just made counts as there while
	// Setup's row catches up (its own check runs every 15 minutes).
	labelMade = 20 * time.Minute
)

// installedForgetEvery is how often GET /installed may make the GitHub App
// forget an installation's cache, over all visits (a reload storm can't
// make it read every installation's token again).
const installedForgetEvery = 10 * time.Second

// firstRun is the first run as one person sees it.
type firstRun struct {
	// Repo is the repository it is about; "" before one is installed.
	Repo  string
	Steps []firstStep
	// Done: every step is done.
	Done bool
	// Left is the steps still left on the Setup tab (setupTab, the number
	// every page shows), read once every step is done: Setup's "every step
	// is done" fold shows only when it is 0 (#3536).
	Left int
	// Notice is the line at the top ("Mergepace is installed on …").
	Notice string
	// Waiting: the organization's owner must accept the install first.
	// Had marks the repositories the person had when they asked
	// (repoMarks), so the check can name the one that is new; with more
	// than firstHadMax, Had is "" and Have counts them instead.
	Waiting bool
	Had     string
	Have    int
	Many    bool
	// Poll is how many seconds until the page checks again; 0: it
	// doesn't.
	Poll int
	// Open is the step to do now (its ID), sent back with each check so a
	// check that finds step 4 done opens the Overview.
	Open string
	// Task is the "Write a first task" form, while step 4 offers it.
	Task *firstTask
}

// firstStep is one step of the first run.
type firstStep struct {
	ID, Title string
	N         int
	Done      bool
	// Now: the step to do now (only one is).
	Now bool
	// Text says where the step stands, in one or two sentences.
	Text string
	// Links are its buttons; the first is the filled one when Now.
	Links []setupLink
	// Copy is lines to add to a file by hand (the Copy fallback).
	Copy  string
	Guide string
}

// firstTask is the "Write a first task" form: the folder for the Paths:
// line is picked, never typed.
type firstTask struct {
	Folders []string
}

// firstFacts are the facts the steps are worked out from.
type firstFacts struct {
	repo  string
	label string
	// labelOK: the task label exists (Setup's task label row);
	// labelRead: that row was read.
	labelOK, labelRead bool
	// file is what the repository's own .mergepace.yml says (repoAlerts).
	file repoAlerts
	// labels is what creating the label still needs from the code host.
	labels codehost.Trip
	// added: an agent was added (a worker key or a launcher); agent, at:
	// the last agent that asked Mergepace for anything, and when.
	added, addedKnown bool
	addedAt           time.Time
	agent             string
	agentAt           time.Time
	// took: the first task an agent took (its task and agent, and when).
	took, tookBy string
	tookAt       time.Time
	// tookSaved: the saved event log holds a claim in repo, older than
	// the events kept in memory.
	tookSaved bool
	// watching: repo is in Watch only. gave: the "would have" hand-out
	// Mergepace recorded there instead of a task taken ("given #12 to a
	// builder").
	watching bool
	gave     string
	merged   time.Time
	canEdit  bool
	// why says why the last press of "Open the pull request" opened
	// nothing (settingsWhy), "" when it didn't fail.
	why      string
	tokensOn bool
	// seenDone: every step was seen done for repo before, by this copy
	// (labelTried.wasDone) or noted by any copy (Noted.FirstRunDone), so
	// it stays done when the facts behind it have aged out of the events
	// log, after a restart too.
	seenDone bool
	// checkedAt is when Setup's checks last ran for repo: a button on
	// Setup (Check again, Create the label) runs them again, which makes the
	// slow facts kept for it stale.
	checkedAt time.Time
}

// firstRunFacts reads repo's facts, from what the server holds: the Setup
// checks, the events log and, only while step 2 is open, the repository's
// own .mergepace.yml (one read per push) and the code host's permissions.
func (s *Server) firstRunFacts(ctx context.Context, r *http.Request, repo string) firstFacts {
	f := firstFacts{repo: repo, label: "agent-ready", tokensOn: s.Tokens != nil && s.Router != nil}
	if repo == "" {
		return f
	}
	if label, err := s.taskLabel(ctx, repo); err == nil && strings.TrimSpace(label) != "" {
		f.label = label
	}
	if s.Setup != nil {
		rows, at, ok := s.Setup.Latest(repo)
		f.checkedAt = at
		for _, row := range rows {
			if !ok || row.Key != setupcheck.KeyTaskLabel {
				continue
			}
			switch {
			case labelThere(row):
				// On issues, or there and on no issue yet.
				f.labelOK, f.labelRead = true, true
			case labelMissing(row):
				f.labelOK, f.labelRead = false, true
			}
			// Not known (couldn't be read): not there, so the page
			// still offers what creating it needs.
		}
	}
	if s.firstRunSeenDone(repo) {
		f.seenDone = true
		return f
	}
	if m, known := s.modeOf(repo); known && m == settings.ModeWatch {
		f.watching = true
		if s.Events != nil {
			f.gave = wouldHaveGiven(s.Events.KeptLonger(repo))
		}
	}
	if s.Events != nil {
		f.readEvents(s.Events.Recent(repo, events.KeepPerRepo))
		// next_task's answers are stats only, so they never show in
		// Recent: an agent that asked for work and got none (a new
		// repository has no task yet) is still connected.
		if e, ok := s.Events.LastAsked(repo); ok && (f.agent == "" || e.At.After(f.agentAt)) {
			f.agent, f.agentAt = e.Agent, e.At
		}
	}
	s.savedFirstFacts(ctx, &f)
	if !f.labelOK {
		f.canEdit = s.firstCanEdit(ctx, r, repo)
		f.why = settingsWhy(r.URL.Query(), settingsChanges["create-label"])
		// The head, then the file only when it moved, and the code host's
		// permissions: the slow, shared facts, kept per repository
		// (firstSlow), so this never waits on the code host for long.
		slow := s.firstLabels.slow.get(ctx, s, repo, firstWant{labels: f.canEdit}, f.checkedAt)
		f.file, f.labels = slow.file, slow.labels
		if slow.labelMade {
			f.labelOK, f.labelRead = true, true
		}
	}
	return f
}

// readEvents fills in the facts from repo's newest events (newest first).
func (f *firstFacts) readEvents(list []events.Event) {
	for _, e := range list {
		switch e.Kind {
		case events.WorkerKeyMade, events.LauncherAdded:
			f.added, f.addedKnown = true, true
			f.addedAt = e.At
		case events.ClaimGranted:
			f.took, f.tookBy, f.tookAt = e.Task, e.Agent, e.At
		case events.PRMerged:
			if markedAgentMerge(e) {
				f.merged = e.At
			}
		}
		if e.Agent != "" && f.agent == "" && agentAsked[e.Kind] {
			f.agent, f.agentAt = e.Agent, e.At
		}
	}
}

// firstKeysMax bounds the live keys addedSaved looks through.
const firstKeysMax = 5000

// savedFirstFacts fills in from what is saved what the events kept in
// memory may not show: whether repo was added (addedSaved) and whether a
// task was ever claimed there. The claim may be older than the events kept
// in memory (a restart, or a busy repository): the saved log says.
func (s *Server) savedFirstFacts(ctx context.Context, f *firstFacts) {
	if !f.added {
		s.addedSaved(ctx, f)
	}
	if f.took == "" && s.RepoClaimed != nil {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if yes, err := s.RepoClaimed(cctx, f.repo); err == nil && yes {
			f.tookSaved = true
		}
		cancel()
	}
}

// addedSaved fills in step 3 from what is saved and so survives a restart,
// unlike the events log: a working access or worker key for repo, or a
// launcher added to it.
func (s *Server) addedSaved(ctx context.Context, f *firstFacts) {
	if s.Issued != nil {
		for i, t := range s.Issued.Live(s.Now()) {
			if i == firstKeysMax {
				break
			}
			if t.Kind == agenttoken.KindStart {
				continue // a start's own key: made by Mergepace, not added
			}
			if strings.EqualFold(t.Repo, f.repo) || slices.ContainsFunc(t.Repos, func(r string) bool { return strings.EqualFold(r, f.repo) }) {
				f.added = true
				if !f.addedKnown || t.Issued.Before(f.addedAt) {
					f.addedKnown, f.addedAt = true, t.Issued
				}
			}
		}
	}
	if f.added || s.Launch.Store == nil {
		return
	}
	lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if list, err := s.Launch.Store.RepoLaunchers(lctx, f.repo); err == nil && len(list) > 0 {
		f.added = true
	}
}

// wouldHaveGiven is the newest hand-out Watch only would have made in
// list ("given #12 to a builder"), "" when there is none.
func wouldHaveGiven(list []events.Event) string {
	var out string
	var at time.Time
	for _, e := range list {
		if e.Kind == events.WouldHave && strings.HasPrefix(e.Detail, "given ") && (out == "" || e.At.After(at)) {
			out, at = e.Detail, e.At
		}
	}
	return out
}

// agentAsked are the kinds that say an agent asked Mergepace for
// something (it is connected).
var agentAsked = map[string]bool{events.ClaimGranted: true, events.ClaimReleased: true, events.CanMerge: true, events.Approved: true}

// firstRunFor works out the first run for repo ("" before one is
// installed) and records the steps first seen done.
func (s *Server) firstRunFor(ctx context.Context, r *http.Request, repo string) *firstRun {
	fr := s.firstRunState(ctx, r, repo)
	if fr.Done && repo != "" {
		s.firstLabels.leftReads.Add(1)
		fr.Left, _ = s.setupTab(ctx, repo)
	}
	return fr
}

// firstRunOpen is the first run All repositories shows above the list:
// nil once it is done. A first run seen done before (this copy, or noted
// by any copy) is answered from that saved fact alone, and none is ever
// counted against Setup here (setupTab): the page doesn't show it then
// (#6276).
func (s *Server) firstRunOpen(ctx context.Context, r *http.Request, repo string) *firstRun {
	if repo != "" && s.firstRunSeenDone(repo) {
		return nil
	}
	if fr := s.firstRunState(ctx, r, repo); !fr.Done {
		return fr
	}
	return nil
}

// firstRunSeenDone reports whether repo's first run was seen done, by this
// copy or noted by any copy (setupcheck.Noted.FirstRunDone).
func (s *Server) firstRunSeenDone(repo string) bool {
	return s.firstLabels.wasDone(repo) || !s.noted(repo).FirstRunDone.IsZero()
}

// firstRunState is firstRunFor without the steps left on Setup (Left).
func (s *Server) firstRunState(ctx context.Context, r *http.Request, repo string) *firstRun {
	f := s.firstRunFacts(ctx, r, repo)
	fr := s.firstRunSteps(f)
	if fr.Done && !f.seenDone && repo != "" {
		s.firstLabels.noteDone(repo)
		s.note(ctx, repo, setupcheck.Noted{FirstRunDone: s.Now()}) // kept, so it never shows again
	}
	if fr.Task != nil {
		fr.Task.Folders = s.firstLabels.slow.get(ctx, s, repo, firstWant{folders: true}, f.checkedAt).folders
	}
	s.recordOnboarding(f)
	return fr
}

// firstRunSteps turns the facts into the four steps.
func (s *Server) firstRunSteps(f firstFacts) *firstRun {
	fr := &firstRun{Repo: f.repo}
	gh := s.webBase() + "/" + f.repo
	connected := f.agent != ""
	steps := []firstStep{
		{ID: stepCode, Title: "Where's the code?", Done: f.repo != ""},
		// An agent took a task: the work was found, whichever way (another
		// task source, or Setup's row not read).
		{ID: stepWork, Title: "Where's the work?", Done: f.labelOK || f.took != "" || f.tookSaved || f.gave != "" || f.seenDone},
		{ID: stepAgent, Title: "Add an agent", Done: f.added || connected || f.took != "" || f.tookSaved || f.seenDone},
		// In Watch only nothing is taken: what Mergepace would have handed
		// out finishes it.
		{ID: stepCheck, Title: "Check it works", Done: f.took != "" || f.tookSaved || f.gave != "" || f.seenDone},
	}
	open := -1
	for i := range steps {
		steps[i].N = i + 1
		steps[i].Guide = firstRunGuide[steps[i].ID]
		if open < 0 && !steps[i].Done {
			open = i
			steps[i].Now = true
		}
	}
	fr.Done = open < 0
	if open >= 0 {
		fr.Open = steps[open].ID
	}
	for i := range steps {
		st := &steps[i]
		switch st.ID {
		case stepCode:
			if st.Done {
				st.Text = "Mergepace is installed on " + f.repo + "."
			} else {
				st.Text = "Install Mergepace on the repositories agents work on. GitHub brings you back here."
				if u := s.installURLCached(); u != "" {
					st.Links = []setupLink{{Text: "Install on " + hostName + " ↗", Href: u}}
				}
			}
		case stepWork:
			s.workStep(st, f, gh)
		case stepAgent:
			switch {
			case st.Done:
				st.Text = "An agent was added."
			case !steps[0].Done:
				st.Text = "Opens after step 1."
			case f.canEdit && s.Settings != nil:
				// "Set up my team" (team.go): one click shows what turns
				// on before saving, then goes on into "Add agents".
				st.Text = "Pick who works on " + f.repo + " in one click: Mergepace shows what turns on before it saves. Then copy one line and run it on your computer or server."
				st.Links = []setupLink{{Text: "Set up my team", Href: repoPath(f.repo) + "/agents?team=" + teamSetUp + "#team"}}
			default:
				st.Text = "Copy one line and run it on your computer or server. It installs the worker and signs it in."
				st.Links = []setupLink{{Text: "Add an agent", Href: repoPath(f.repo) + "/agents"}}
			}
		case stepCheck:
			s.checkStep(st, fr, f, gh)
		}
		if st.Now && len(st.Links) > 0 {
			st.Links[0].Primary = true
		}
	}
	if !fr.Done && open >= 2 {
		fr.Poll = int(firstRunPollAgent / time.Second)
	}
	if !fr.Done && open == 1 && f.canEdit {
		fr.Poll = int(firstRunPollWork / time.Second) // the settings change may land
	}
	fr.Steps = steps
	return fr
}

// workStep fills in step 2: the task label, switched on by one
// .mergepace.yml change.
func (s *Server) workStep(st *firstStep, f firstFacts, gh string) {
	switch {
	case st.Done:
		st.Text = hostName + " issues with the label " + f.label + " are tasks for agents."
		return
	case f.repo == "":
		st.Text = "Opens after step 1."
		return
	case f.file.CreateLabel == setupcheck.Yes:
		st.Text = "The settings change is in. Mergepace is creating the label " + f.label + "."
		return
	}
	st.Text = "Agents take " + hostName + " issues with the label " + f.label + ". " +
		"One settings change lets Mergepace create the label; it writes nothing before that change is in."
	if !f.canEdit {
		st.Text += " Ask an admin of " + f.repo + " to do this step."
		return
	}
	switch {
	case len(f.labels.Ask) > 0 && f.labels.Link != "":
		st.Links = append(st.Links, setupLink{Text: f.labels.Ask[0].Button + " ↗", Href: f.labels.Link})
		st.Text += " It needs one more permission on " + hostName + " first: " + f.labels.Ask[0].Permission + "."
	case slices.Contains(f.labels.Cannot, codehost.Labels):
		st.Text = "Agents take " + hostName + " issues with the label " + f.label + ". On " + hostName +
			", open Issues, then Labels, then New label, and name it " + f.label + "."
		st.Links = []setupLink{{Text: "Open labels on " + hostName + " ↗", Href: s.hostPage(codehost.PageLabels, f.repo, gh)}}
		return
	}
	if f.file.Broken && f.file.Branch != "" {
		// Adding to a file that can't be read would leave it unreadable.
		st.Text = "Mergepace can't read " + config.FileName + " on " + f.file.Branch +
			" (it isn't valid YAML), so it uses none of its settings there. Fix the file on " + hostName + ", then this step goes on."
		st.Links = []setupLink{{Text: "Open " + config.FileName + " ↗", Href: editLink(s.webBase(), f.repo, f.file.Branch, config.FileName)}}
		return
	}
	if f.file.Branch == "" {
		return
	}
	// One button opens the pull request; the person merges it. The copy
	// steps stay only for when it couldn't be opened.
	st.Links = append(st.Links, setupLink{Text: "Open the pull request", Primary: true, Action: settingsChangeAction(f.repo, "create-label", "/"), Reload: true})
	if f.why != "" {
		st.Text += " " + f.why
		if l, copyText := settingsChangeLink(s.webBase(), f.repo, f.file); l.Href != "" {
			st.Links = append(st.Links, l)
			st.Copy = copyText
			if copyText != "" {
				st.Text += " " + labelChangeHow(f.file.LabelHow)
			}
		}
	}
}

// editLink is the code host's page for editing file on branch of repo, the
// host's pages being at web, from its adapter; repo's own page when the
// adapter has no editor page (as hostPage falls back).
func editLink(web, repo, branch, file string) string {
	// hostWeb returns a concrete type today, so this check always holds;
	// it matters once hostWeb returns an interface and another code host's
	// pages may have no editor.
	var h any = hostWeb(web)
	if e, ok := h.(codehost.Editor); ok {
		if u, ok := e.EditLink(repo, branch, file); ok && u != "" {
			return u
		}
	}
	return web + "/" + repo
}

// newFileLink is the code host's page for adding file with content on
// branch of repo, already filled in, the host's pages being at web, from
// its adapter; repo's own page when the adapter has no such page (as
// editLink falls back).
func newFileLink(web, repo, branch, file, content string) string {
	var h any = hostWeb(web) // always a NewFiler today, as in editLink
	if n, ok := h.(codehost.NewFiler); ok {
		if u, ok := n.NewFileLink(repo, branch, file, content); ok && u != "" {
			return u
		}
	}
	return web + "/" + repo
}

// newIssueLink is the code host's page for opening an issue in repo with
// body and labels filled in, the host's pages being at web, from its
// adapter; repo's own page when the adapter has no such page.
func newIssueLink(web, repo, body string, labels []string) string {
	var h any = hostWeb(web) // always a NewIssuer today, as in editLink
	if n, ok := h.(codehost.NewIssuer); ok {
		if u, ok := n.NewIssueLink(repo, body, labels); ok && u != "" {
			return u
		}
	}
	return web + "/" + repo
}

// labelChangeHow says how to make the change in an existing file, so it
// never gets a second tasks: section (config.CreateLabelChange).
func labelChangeHow(how string) string {
	switch how {
	case config.LabelAddUnder:
		return "In " + config.FileName + ", add this line under tasks:, then commit:"
	case config.LabelSetTrue:
		return "In " + config.FileName + ", change create_label under tasks: to true, then commit:"
	}
	return "Add these lines to " + config.FileName + ", then commit:"
}

// settingsChangeLink opens the settings change on the code host, already
// filled in when the file doesn't exist yet; when it does, the host's
// editor opens and copyText is the lines to add (the host's new-file page
// can't add to a file).
func settingsChangeLink(web, repo string, file repoAlerts) (l setupLink, copyText string) {
	if file.Branch == "" {
		return setupLink{}, ""
	}
	if file.Exists {
		lines := file.LabelLines
		if lines == "" {
			lines = config.CreateLabelLines
		}
		return setupLink{Text: "Open the settings change ↗", Href: editLink(web, repo, file.Branch, config.FileName)}, lines
	}
	return setupLink{Text: "Open the settings change ↗", Href: newFileLink(web, repo, file.Branch, config.FileName, config.CreateLabelLines)}, ""
}

// checkStep fills in step 4: the agent connects, takes a first task, then
// the Overview.
func (s *Server) checkStep(st *firstStep, fr *firstRun, f firstFacts, gh string) {
	who := shownName(f.agent)
	if who == "" {
		who = "Your agent"
	}
	switch {
	case st.Done && f.took == "" && !f.tookSaved && f.gave != "":
		st.Text = "Would have " + f.gave + ". Mergepace is only watching: turn it on from Today when you're happy with what it would do."
		st.Links = []setupLink{{Text: "Open Today", Href: repoPath(f.repo), Primary: true}}
	case st.Done:
		by, took := shownName(f.tookBy), f.took
		if by == "" {
			by = "An agent"
		}
		if took == "" {
			took = "a first task"
		}
		st.Text = by + " took " + took + "."
		st.Links = []setupLink{{Text: "Open Today", Href: repoPath(f.repo), Primary: true}}
	case f.repo == "":
		st.Text = "Opens after step 1."
	case f.agent == "":
		if !st.Now {
			st.Text = "Opens after step 3."
			return
		}
		st.Text = "Waiting for your computer…"
	case !f.labelOK:
		st.Text = who + " is connected. Merge the Mergepace settings change first, so the label exists."
		if l, _ := settingsChangeLink(s.webBase(), f.repo, f.file); l.Href != "" && f.file.CreateLabel != setupcheck.Yes {
			st.Links = []setupLink{l}
		}
	default:
		st.Text = who + " is connected. Write a first task: " + hostName +
			"'s new-issue page opens with the label and a Paths: line filled in. Then this page waits until an agent takes it."
		if f.watching {
			st.Text = who + " is connected. Write a first task: " + hostName +
				"'s new-issue page opens with the label and a Paths: line filled in. Mergepace is only watching, so it hands nothing out: this page waits until it records whom it would have given the task to."
		}
		fr.Task = &firstTask{} // its folders: firstRunFor
	}
}

// installURLCached is installURL without waiting long: the App's slug is
// cached after the first read.
func (s *Server) installURLCached() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.installURL(ctx)
}

// recordOnboarding records each step first seen done, once per repository
// and step on this server copy, at the time of the fact behind it when
// known.
func (s *Server) recordOnboarding(f firstFacts) {
	if s.Events == nil || f.repo == "" {
		return
	}
	now := s.Now()
	at := func(t time.Time) time.Time {
		if t.IsZero() {
			return now
		}
		return t
	}
	add := func(step string, when time.Time) { s.addOnboarding(f.repo, step, at(when)) }
	add(events.OnboardingCode, time.Time{})
	if f.labelOK {
		add(events.OnboardingWork, time.Time{})
	}
	if f.addedKnown {
		add(events.OnboardingAgent, f.addedAt)
	}
	if f.agent != "" {
		add(events.OnboardingConnected, f.agentAt)
	}
	if f.took != "" {
		add(events.OnboardingTaskTaken, f.tookAt)
	}
	if !f.merged.IsZero() {
		add(events.OnboardingFirstMerge, f.merged)
	}
}

// addOnboarding records repo's onboarding step once (per repository and
// step on this server copy), at when.
func (s *Server) addOnboarding(repo, step string, when time.Time) {
	s.Events.AddOnce(events.Event{Repo: repo, Kind: events.OnboardingStep, Detail: step, At: when},
		"onboarding "+step, time.Time{})
}

// noteFirstMerge records the onboarding step first_merge for an agent's
// pull request merging (e, a pr_merged event), with the merge's time. It
// is called where the merge is recorded, because the first run is done
// once a task is taken, so firstRunFacts stops reading events before any
// pull request merges. A merge recorded while the repository's lists
// couldn't be read (no "agent" mark) is no first merge: it may be a
// person's.
func (s *Server) noteFirstMerge(e events.Event) {
	if s.Events == nil || e.Repo == "" || e.Kind != events.PRMerged || !markedAgentMerge(e) {
		return
	}
	at := e.At
	if at.IsZero() {
		at = s.Now()
	}
	s.addOnboarding(e.Repo, events.OnboardingFirstMerge, at)
}

// markedAgentMerge says whether e, a pr_merged event, is marked an
// agent's ("agent <branch>"). Unlike agentMerge (the merge brake's fail
// closed reading), a merge recorded without a mark doesn't count.
func markedAgentMerge(e events.Event) bool {
	return strings.HasPrefix(e.Detail, "agent ")
}

// labelTried remembers when labelFromFile last tried each repository, so a
// refusal isn't asked again on every page view.
type labelTried struct {
	mu sync.Mutex
	at map[string]labelTry // lower-case repo →
	// forgot is when GET /installed last made the App forget an
	// installation's cache.
	forgot time.Time
	// finished: repositories whose first run this server saw done
	// (lower case), at most labelTriedMax, so it never comes back while
	// this copy runs. Full, it gives up the busiest organization's
	// oldest, never another organization's (#3508).
	finished *listcache.LRU[string, bool]
	// slow keeps the slow facts the steps need from the code host.
	slow firstSlow
	// leftReads counts the first runs counted against Setup (setupTab,
	// firstRunFor), for tests.
	leftReads atomic.Int64
	// accessAt is when a kept access answer was last asked for behind the
	// first run, per person and repository (firstCanEdit); mu guards it.
	accessAt map[string]time.Time
}

// wasDone says whether repo's first run was seen done.
func (l *labelTried) wasDone(repo string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.finished == nil {
		return false
	}
	done, _ := l.finished.Get(strings.ToLower(repo))
	return done
}

// noteDone remembers that repo's first run is done. Past labelTriedMax
// repositories the busiest organization's oldest mark goes (the facts are
// the fallback).
func (l *labelTried) noteDone(repo string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.finished == nil {
		l.finished = listcache.NewLRU[string, bool](labelTriedMax, labelTriedMax, ownerOf)
	}
	l.finished.Put(strings.ToLower(repo), true)
}

// labelTry is one try at creating a repository's label.
type labelTry struct {
	at   time.Time
	made bool
}

// made says whether repo's label was made (or found) within labelMade, so
// Setup's row, checked again in the background, may still lag behind.
func (l *labelTried) made(repo string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.at[strings.ToLower(repo)]
	return ok && t.made && now.Sub(t.at) < labelMade
}

// try says whether repo may be tried now, and notes the try.
func (l *labelTried) try(repo string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := strings.ToLower(repo)
	if t, ok := l.at[key]; ok && now.Sub(t.at) < labelRetry {
		return false
	}
	if l.at == nil {
		l.at = map[string]labelTry{}
	}
	if len(l.at) >= labelTriedMax {
		for k, t := range l.at {
			if now.Sub(t.at) >= labelMade {
				delete(l.at, k)
			}
		}
		if len(l.at) >= labelTriedMax {
			return false // try again once older tries have aged out
		}
	}
	l.at[key] = labelTry{at: now}
	return true
}

// done notes that repo's label exists now.
func (l *labelTried) done(repo string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.at == nil {
		l.at = map[string]labelTry{}
	}
	l.at[strings.ToLower(repo)] = labelTry{at: now, made: true}
}

// mayForget says whether an installation's cache may be forgotten now.
func (l *labelTried) mayForget(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.forgot.IsZero() && now.Sub(l.forgot) < installedForgetEvery {
		return false
	}
	l.forgot = now
	return true
}

// labelFromFile creates repo's task label when the repository's own
// .mergepace.yml on its default branch turns tasks.create_label on and the
// label is missing (Setup's row), then checks Setup again. It says whether
// the label exists now. A repository is tried at most once a minute.
func (s *Server) labelFromFile(ctx context.Context, repo string) bool {
	if s.GitHub == nil || s.RepoFiles == nil {
		return false
	}
	if s.repoAlertsFor(ctx, repo, statusIssueFresh).CreateLabel != setupcheck.Yes {
		return false
	}
	if s.Setup != nil {
		if rows, _, ok := s.Setup.Latest(repo); ok {
			for _, row := range rows {
				if row.Key == setupcheck.KeyTaskLabel && labelThere(row) {
					return true // there already
				}
			}
		}
	}
	if s.firstLabels.made(repo, s.Now()) {
		return true
	}
	if !s.firstLabels.try(repo, s.Now()) {
		return false
	}
	status, problem := s.createTaskLabel(ctx, repo, "tasks.create_label in "+config.FileName)
	if status != 0 {
		s.Log.Info("first run: the task label wasn't created; trying again later", "repo", repo, "status", status, "why", problem)
		return false
	}
	s.firstLabels.done(repo, s.Now())
	if s.Setup != nil {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		s.goBackground("first run: Setup check after the label", func() {
			defer cancel()
			_ = s.refreshSetup(rctx, repo)
		})
	}
	return true
}

// labelAfterPush runs after a push to repo's default branch: when it
// added, changed or removed .mergepace.yml, the read of it kept for repo
// (repoAlertsFor: the status issue, the start event, Add agents › CI) is
// dropped, so nothing reuses the read from before the push, and then, on
// a server that can make labels, labelFromFile runs in the background so
// the label exists as soon as the change lands.
func (s *Server) labelAfterPush(repo string, changed []webhookCommit) {
	if s.RepoFiles == nil {
		return
	}
	touched := slices.ContainsFunc(changed, func(c webhookCommit) bool {
		return slices.Contains(c.Added, config.FileName) || slices.Contains(c.Modified, config.FileName) || slices.Contains(c.Removed, config.FileName)
	})
	if !touched {
		return
	}
	s.goBackground("first run: label after a push", func() {
		s.forgetHead(repo)
		if s.GitHub == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		s.labelFromFile(ctx, repo)
		s.firstLabels.slow.reset(repo) // a step may be done now: show it on the next load
	})
}

// forgetHead drops the default branch's head read kept for repo
// (repoAlertsFor), so the next read sees a push at once. It waits for a
// read under way, which would otherwise keep the old head after it.
func (s *Server) forgetHead(repo string) {
	s.firstLabels.slow.reset(repo)
	defer s.statusIssue.lock(repo)()
	s.statusIssue.forgetAlerts(repo)
}

// webhookCommit is one commit of a push event: the files it added,
// changed and removed.
type webhookCommit struct {
	Added    []string `json:"added"`
	Modified []string `json:"modified"`
	Removed  []string `json:"removed"`
}

// firstRunRepo is the repository the person's first run is about: the
// last one they opened, else their first. "" when they have none.
func (s *Server) firstRunRepo(r *http.Request, mine []string) string {
	if len(mine) == 0 {
		return ""
	}
	if repo := s.lastRepo(r, mine); repo != "" {
		return repo
	}
	return mine[0]
}

// firstRunNext is the line Overview and Agents show while repo's first run
// isn't done: the step to do next, with a link to it. nil when done.
type firstNext struct {
	N     int
	Title string
	Link  string
	// The step's own text and button, for the Setup tab, which shows the
	// next step with the same button as the first run (ui design,
	// section 1): Button is the step's filled one (nil when it has none,
	// e.g. while waiting), Task the "Write a first task" picker.
	Repo   string
	Text   string
	Button *setupLink
	Task   *firstTask
}

func (s *Server) firstRunNext(ctx context.Context, r *http.Request, repo string) *firstNext {
	fr := s.firstRunFor(ctx, r, repo)
	if fr.Done {
		return nil
	}
	for _, st := range fr.Steps {
		if st.Now {
			n := &firstNext{N: st.N, Title: st.Title, Link: repoPath(repo) + "/setup#step-" + st.ID,
				Repo: fr.Repo, Text: st.Text}
			if st.ID == stepCheck && fr.Task != nil {
				n.Task = fr.Task
			} else if len(st.Links) > 0 {
				b := st.Links[0]
				b.Primary = true
				n.Button = &b
			}
			return n
		}
	}
	return nil
}

// firstRunOn says whether the first run is shown at all: it needs the
// GitHub App (step 1 installs it) and the Setup checks (step 2 reads the
// task label row). With a token instead (no App), there is nothing to
// install and no step it could guide, so it never shows.
func (s *Server) firstRunOn() bool { return s.App != nil && s.Setup != nil }

// firstNextFor is firstRunNext within a few seconds, for a page; nil when
// the first run is off (firstRunOn).
func (s *Server) firstNextFor(r *http.Request, repo string) *firstNext {
	if !s.firstRunOn() {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	return s.firstRunNext(ctx, r, repo)
}

// startPage is GET /start: it sends the person to the Setup tab of the
// repository asked for (or theirs), the one checklist, so old links and
// bookmarks keep working. With no repository yet, or with two or more and
// none asked for, it goes home (the list of repositories), where the first
// run's first step (install Mergepace) is shown.
func (s *Server) startPage(w http.ResponseWriter, r *http.Request) {
	if !s.firstRunOn() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	mine := s.myReposNow(r)
	repo, ok := s.startRepo(r, mine)
	if !ok {
		http.Redirect(w, r, "/start", http.StatusSeeOther)
		return
	}
	if repo == "" || (len(mine) > 1 && strings.TrimSpace(r.URL.Query().Get("repo")) == "") {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, repoPath(repo)+"/setup", http.StatusSeeOther)
}

// startPart is GET /start/part: the first run's panel, for the page's
// checks while it waits. When the step it was showing as open (open=…)
// was step 4 and everything is done now, it opens the Overview.
func (s *Server) startPart(w http.ResponseWriter, r *http.Request) {
	if !s.firstRunOn() {
		w.Header().Set("HX-Redirect", "/")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	waiting := r.URL.Query().Get("waiting") == "1"
	if waiting && s.Auth != nil {
		// Still waiting for the owner: ask GitHub again, for this person.
		_, _ = s.Auth.ForgetRepos(r)
	}
	mine := s.myReposNow(r)
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	var fr *firstRun
	if waiting {
		before, ok := parseBefore(r.URL.Query())
		if !ok {
			http.Error(w, "This check's link is wrong. Reload the page.", http.StatusBadRequest)
			return
		}
		var home bool
		if fr, home = s.waitingRun(ctx, r, mine, before); home {
			// Something changed that can't be named: the home page shows it.
			w.Header().Set("HX-Redirect", "/")
		}
	} else {
		repo, ok := s.startRepo(r, mine)
		if !ok {
			http.Error(w, "You can't open this repository. Reload the page.", http.StatusNotFound)
			return
		}
		fr = s.firstRunFor(ctx, r, repo)
		if fr.Done && r.URL.Query().Get("open") == stepCheck {
			w.Header().Set("HX-Redirect", repoPath(fr.Repo))
		}
	}
	d := s.page(r, pageData{Repos: mine, First: fr})
	s.render(w, "home", "firstrun", d)
}

// startRepo is the repository ?repo= names, when the person can see it,
// else theirs (firstRunRepo). ok is false for one they can't see.
func (s *Server) startRepo(r *http.Request, mine []string) (string, bool) {
	q := strings.TrimSpace(r.URL.Query().Get("repo"))
	if q == "" {
		return s.firstRunRepo(r, mine), true
	}
	// An exact match first, so two names that differ only in letter case
	// each open their own Setup.
	for _, m := range mine {
		if m == q {
			return m, true
		}
	}
	for _, m := range mine {
		if strings.EqualFold(m, q) {
			return m, true
		}
	}
	return "", false
}

// firstHadMax bounds the repositories a waiting check carries marks of;
// past it, it carries their number only.
const firstHadMax = 200

// repoMark is a short mark of repo (any case), so the waiting check's link
// can say which repositories the person had without naming them.
func repoMark(repo string) string {
	h := sha256.Sum256([]byte(strings.ToLower(repo)))
	return hex.EncodeToString(h[:4])
}

// knownRepos is what the person had before installing: marks of each, or
// (more than firstHadMax) only how many.
type knownRepos struct {
	marks map[string]bool // nil: only n is known
	n     int
}

// knownOf is mine as knownRepos, with marks of each when there are at
// most most of them (most < 0: any number).
func knownOf(mine []string, most int) knownRepos {
	k := knownRepos{n: len(mine)}
	if most < 0 || len(mine) <= most {
		k.marks = make(map[string]bool, len(mine))
		for _, m := range mine {
			k.marks[repoMark(m)] = true
		}
	}
	return k
}

// added lists mine's repositories that k doesn't hold, in mine's order;
// changed says, when k knows only a number, that there are more now
// (which ones can't be told).
func (k knownRepos) added(mine []string) (added []string, changed bool) {
	if k.marks == nil {
		return nil, len(mine) > k.n
	}
	for _, m := range mine {
		if !k.marks[repoMark(m)] {
			added = append(added, m)
		}
	}
	return added, len(added) > 0
}

// parseBefore reads a waiting check's had= (marks) or have= (a number);
// false for anything else.
func parseBefore(q url.Values) (knownRepos, bool) {
	if q.Has("had") {
		k := knownRepos{marks: map[string]bool{}}
		if v := q.Get("had"); v != "" {
			list := strings.Split(v, ",")
			if len(list) > firstHadMax {
				return knownRepos{}, false
			}
			for _, m := range list {
				if len(m) != 8 || strings.Trim(m, "0123456789abcdef") != "" {
					return knownRepos{}, false
				}
				k.marks[m] = true
			}
		}
		k.n = len(k.marks)
		return k, true
	}
	n, err := strconv.Atoi(q.Get("have"))
	if err != nil || n < 0 {
		return knownRepos{}, false
	}
	return knownRepos{n: n}, true
}

// waitingRun is the first run while the organization's owner hasn't
// accepted the install, before being what the person had when they asked.
// Once a repository is new, it is the installed state, about that one;
// home is true when there are more repositories but which is new can't be
// told (the home page then shows them).
func (s *Server) waitingRun(ctx context.Context, r *http.Request, mine []string, before knownRepos) (fr *firstRun, home bool) {
	added, changed := before.added(mine)
	if len(added) > 0 {
		return s.installedRun(ctx, r, added[0]), false
	}
	fr = s.firstRunSteps(firstFacts{label: "agent-ready"})
	fr.Waiting = true
	if before.marks != nil {
		marks := make([]string, 0, len(before.marks))
		for m := range before.marks {
			marks = append(marks, m)
		}
		slices.Sort(marks)
		fr.Had = strings.Join(marks, ",")
	} else {
		fr.Many, fr.Have = true, before.n
	}
	fr.Poll = int(firstRunPollOwner / time.Second)
	fr.Notice = "Waiting for the organization's owner. " + hostName +
		" sent them your request to install Mergepace. This page updates by itself once they accept."
	fr.Steps[0].Links = nil
	return fr, changed
}

// installedRun is the first run just after repo was installed, with the
// line saying so.
func (s *Server) installedRun(ctx context.Context, r *http.Request, repo string) *firstRun {
	// Before the first run records its own events for repo, which would
	// make it look known.
	s.startWatching(ctx, repo)
	fr := s.firstRunFor(ctx, r, repo)
	fr.Notice = "Mergepace is installed on " + fr.Repo + ". Next: the steps below."
	return fr
}

// startTask is GET /start/task: "Write a first task". It opens the code
// host's new-issue page with the task label and a Paths: line for the
// folder the person picked from the repository's own folders (never typed:
// a folder that isn't in the list is refused).
func (s *Server) startTask(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.startRepo(r, s.myReposNow(r))
	if !ok || repo == "" {
		http.Error(w, "You can't open this repository. Go back and pick one of yours.", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	paths := "**"
	if folder := r.URL.Query().Get("folder"); folder != "" {
		if !slices.Contains(s.firstFolders(ctx, repo), folder) {
			http.Error(w, "That folder isn't in "+repo+" any more. Go back and pick another.", http.StatusBadRequest)
			return
		}
		paths = folder + "/**"
	}
	label, err := s.taskLabel(ctx, repo)
	if err != nil || strings.TrimSpace(label) == "" {
		label = "agent-ready"
	}
	http.Redirect(w, r, newIssueLink(s.webBase(), repo, firstTaskBody(paths), []string{label}), http.StatusSeeOther)
}

// firstTaskBody is the new issue's text: what to write, and the Paths:
// line agents are routed by.
func firstTaskBody(paths string) string {
	return "Say what should change, in a few lines.\n\nDone when: say how to tell it's done.\n\nPaths: " + paths + "\n"
}

// firstFoldersMax bounds the folders "Write a first task" offers.
const firstFoldersMax = 50

// firstFolders are the top folders of repo's default branch, from the
// pickers' cached tree ("Write a first task" offers them); none when it
// can't be read.
func (s *Server) firstFolders(ctx context.Context, repo string) []string {
	t, ok := s.pickerTree(ctx, repo)
	if !ok || t == nil {
		return nil
	}
	var out []string
	for _, f := range t.Folders {
		if strings.Contains(f, "/") || strings.HasPrefix(f, ".") {
			continue
		}
		out = append(out, f)
		if len(out) == firstFoldersMax {
			break
		}
	}
	return out
}

// installed is GET /installed, where GitHub's Setup URL comes back after
// the app is installed (setup_action=install) or an organization's owner
// was asked to (setup_action=request). It forgets the person's cached
// repository list first, so the new repository shows at once. It never
// trusts installation_id: it names only a repository the signed-in person
// can see, and only one that is new (newRepos).
func (s *Server) installed(w http.ResponseWriter, r *http.Request) {
	if !s.firstRunOn() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	action := r.URL.Query().Get("setup_action")
	id, err := strconv.ParseInt(r.URL.Query().Get("installation_id"), 10, 64)
	if err != nil || id <= 0 {
		id = 0
	}
	// What the person could see before: the repository to name is one
	// that is new since.
	var before knownRepos
	full := false
	switch {
	case s.Auth != nil:
		var known []string
		known, full = s.Auth.ForgetRepos(r)
		before = knownOf(known, -1)
	case action == "install" || action == "request":
		before, full = knownOf(s.myReposNow(r), -1), true // the App's list, before it is forgotten
	}
	if id > 0 && s.firstLabels.mayForget(s.Now()) {
		s.App.Forget(id)
	}
	if action != "install" && action != "request" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	mine := s.myReposNow(r)
	var added []string
	if action == "install" {
		if added = s.newRepos(ctx, r, mine, before, full, id); len(added) == 0 {
			// Nothing new the person can see (an installation that isn't
			// theirs, or one they could see already): the home page says
			// what to do.
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	d := s.page(r, pageData{Title: "Get started", Repos: mine})
	if action == "install" {
		d.First = s.installedRun(ctx, r, added[0])
	} else {
		// Asked for: wait from what the person sees now.
		d.First, _ = s.waitingRun(ctx, r, mine, knownOf(mine, firstHadMax))
	}
	d.Repo = d.First.Repo
	s.render(w, "home", "layout.html", d)
}

// newRepos are mine's repositories that installation id just added, in
// mine's order. With a full list from before (full), they are the ones
// not in it. Without one (a fresh sign-in, or a list too long to keep),
// they are the installation's own repositories, as GitHub lists them for
// the person's token, that the person can see: never the id alone.
func (s *Server) newRepos(ctx context.Context, r *http.Request, mine []string, before knownRepos, full bool, id int64) []string {
	if full {
		added, _ := before.added(mine)
		return added
	}
	if s.Auth == nil || id == 0 {
		return nil
	}
	inst, err := s.Auth.InstallationRepos(ctx, r, id)
	if err != nil {
		return nil
	}
	var added []string
	for _, m := range mine {
		for _, i := range inst {
			if strings.EqualFold(m, i) {
				added = append(added, m)
				break
			}
		}
	}
	return added
}

// The slow facts of the first run (the code host's reads, which can take
// seconds) are kept per repository so a page never waits on them for long.
const (
	// firstSlowFresh is how long they are reused: as firstRunHeadFresh, so
	// each check of the open page still sees a change that landed.
	firstSlowFresh = firstRunHeadFresh
	// firstSlowWait is the longest a page waits for them; after that it
	// shows the last known answer.
	firstSlowWait = time.Second
	// firstSlowFetch is how long one read of them may take.
	firstSlowFetch = 15 * time.Second
	// firstSlowMax bounds the repositories kept.
	firstSlowMax = 1000
)

// firstWant says which of the slow facts a page needs.
type firstWant struct {
	// labels: the code host's permissions for creating the label (only
	// for people who may change the setup). folders: the top folders for
	// "Write a first task".
	labels, folders bool
}

func (w firstWant) covers(o firstWant) bool {
	return (w.labels || !o.labels) && (w.folders || !o.folders)
}

// firstSlowFacts are the slow facts of one repository.
type firstSlowFacts struct {
	file repoAlerts
	// labelMade: the repository's file switched label creation on and the
	// label exists now.
	labelMade bool
	labels    codehost.Trip
	folders   []string
}

// firstSlowEntry is one repository's slow facts. Its fields are guarded by
// firstSlow.mu.
type firstSlowEntry struct {
	facts   firstSlowFacts
	have    firstWant
	at      time.Time
	loaded  bool
	checked time.Time     // Setup's last check when they were read
	dropped bool          // reset while a read was under way: its answer isn't kept
	done    chan struct{} // closed when the read under way ends; nil when none
}

// firstSlow keeps the slow facts, one read at a time per repository, each
// with its own deadline.
type firstSlow struct {
	mu sync.Mutex
	by map[string]*firstSlowEntry // lower-case repo →
	// after is how a caller waits (time.After when nil); tests swap it for
	// a fake clock.
	after func(time.Duration) <-chan time.Time
	// read is how they are read (readFirstSlow when nil); tests swap it.
	read func(ctx context.Context, repo string, want firstWant) firstSlowFacts
}

// reset forgets repo's facts, so the next page reads them again; a read
// under way won't store its (older) answer.
func (c *firstSlow) reset(repo string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := strings.ToLower(repo)
	if e := c.by[key]; e != nil {
		e.dropped = true
		delete(c.by, key)
	}
}

// get returns repo's slow facts. Fresh ones are returned at once; otherwise
// one read starts (if none is under way) and the caller waits for it up to
// firstSlowWait, then takes the last known facts, or none when nothing is
// kept yet (the steps then render without the code host).
func (c *firstSlow) get(ctx context.Context, s *Server, repo string, want firstWant, checked time.Time) firstSlowFacts {
	key := strings.ToLower(repo)
	c.mu.Lock()
	e := c.by[key]
	if e == nil {
		if c.by == nil {
			c.by = map[string]*firstSlowEntry{}
		}
		if len(c.by) >= firstSlowMax {
			c.evict()
		}
		e = &firstSlowEntry{}
		c.by[key] = e
	}
	if !(e.loaded && e.have.covers(want) && e.checked.Equal(checked) && s.Now().Sub(e.at) < firstSlowFresh) && e.done == nil {
		done := make(chan struct{})
		e.done = done
		go c.fetch(context.WithoutCancel(ctx), s, repo, e, firstWant{labels: e.have.labels || want.labels, folders: e.have.folders || want.folders}, checked, done)
	}
	wait := e.done
	c.mu.Unlock()
	if wait != nil {
		after := c.after
		if after == nil {
			after = time.After
		}
		select {
		case <-wait:
		case <-after(firstSlowWait):
		case <-ctx.Done():
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return e.facts
}

// evict drops a repository with no read under way, the oldest first, to
// make room; mu is held.
func (c *firstSlow) evict() {
	var oldest string
	var at time.Time
	for k, e := range c.by {
		if e.done == nil && (oldest == "" || e.at.Before(at)) {
			oldest, at = k, e.at
		}
	}
	if oldest != "" {
		c.by[oldest].dropped = true
		delete(c.by, oldest)
	}
}

// fetch reads the slow facts and stores them in e, unless it was reset.
func (c *firstSlow) fetch(ctx context.Context, s *Server, repo string, e *firstSlowEntry, want firstWant, checked time.Time, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, firstSlowFetch)
	defer cancel()
	read := c.read
	if read == nil {
		read = s.readFirstSlow
	}
	f := read(ctx, repo, want)
	c.mu.Lock()
	defer c.mu.Unlock()
	if !e.dropped {
		e.facts, e.have, e.at, e.loaded, e.checked = f, want, s.Now(), true, checked
	}
	e.done = nil
	close(done)
}

// readFirstSlow reads the slow facts from the code host.
func (s *Server) readFirstSlow(ctx context.Context, repo string, want firstWant) firstSlowFacts {
	var f firstSlowFacts
	f.file = s.repoAlertsFor(ctx, repo, firstRunHeadFresh)
	if f.file.CreateLabel == setupcheck.Yes {
		// The change landed: create the label now rather than at the next push.
		f.labelMade = s.labelFromFile(ctx, repo)
	}
	if want.labels && !f.labelMade {
		if host := s.codeHost(); host != nil {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			f.labels = codehost.Plan(pctx, host, repo, codehost.Labels)
			cancel()
		}
	}
	if want.folders {
		f.folders = s.firstFolders(ctx, repo)
	}
	return f
}

// Pill is the step's "Done", "Now" or "Later".
func (s firstStep) Pill() *uiPill {
	switch {
	case s.Done:
		return &uiPill{Text: "Done", Tone: toneOK}
	case s.Now:
		return &uiPill{Text: "Now", Tone: toneWarn}
	}
	return &uiPill{Text: "Later"}
}

// firstAccessWait is the longest the first run waits for the person's access
// to be read when none is kept (through pageWait): the page then answers
// without the edit-only parts, and the read ends behind it.
const firstAccessWait = 500 * time.Millisecond

// firstCanEdit is whether the person may change repo's setup, for the first
// run's edit-only parts, from the access answer already kept: the page never
// waits long on the code host for it (#6292). With none kept it starts one
// read (once per person and repository for firstSlowFresh, with a cap) and
// waits for it only up to firstAccessWait; after that it is false (fails
// closed: no edit-only action shows on a guess) and the next load has the
// answer.
func (s *Server) firstCanEdit(ctx context.Context, r *http.Request, repo string) bool {
	if s.canEdit(withKeptHost(ctx), r, repo) {
		return true
	}
	if s.Auth == nil || s.App == nil {
		return false // the answer needs no code host: it is final
	}
	u := s.Auth.Current(r)
	if u == nil {
		return false
	}
	key := strings.ToLower(u.Login + "|" + repo)
	now := s.Now()
	l := &s.firstLabels
	l.mu.Lock()
	if at, ok := l.accessAt[key]; ok && now.Sub(at) < firstSlowFresh {
		l.mu.Unlock()
		return false
	}
	if l.accessAt == nil || len(l.accessAt) >= firstSlowMax {
		l.accessAt = map[string]time.Time{} // bounded: a later load simply asks again
	}
	l.accessAt[key] = now
	l.mu.Unlock()
	rc := r.Clone(context.WithoutCancel(ctx))
	done := make(chan bool, 1)
	s.goBackground("first run access", func() {
		bctx, cancel := context.WithTimeout(rc.Context(), firstSlowFetch)
		defer cancel()
		ok, err := s.editAccess(bctx, rc.WithContext(bctx), repo, false)
		done <- ok && err == nil
	})
	after := l.slow.after
	if after == nil {
		after = time.After
	}
	select {
	case ok := <-done:
		return ok
	case <-after(pageWait(firstAccessWait)):
	case <-ctx.Done():
	}
	return false
}
