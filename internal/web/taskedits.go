package web

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/route"
)

// noteTaskText saves what an issues delivery says about a task's text, for
// the edited_after_label hold (route's editedafterlabel.go, #5319; trust
// design §7): the task label added by a person with write access (or an
// issue opened with it by one), or the text edited by one, makes the text
// as the delivery carries it the approved one, and ends a hold; the text
// edited by anyone else, or by someone whose access can't be read, holds
// the task with their login (fail closed). The text is hashed (never kept)
// and the login is the delivery's sender, a fact the host signs; neither
// changes a rule. Only the delivery's own text is approved, so an old
// delivery sent again approves only the text it carried, and a task whose
// text has changed since stays held. Nothing is saved for an issue that
// isn't a task (no task label), nor without the router's store. An error
// means the delivery should be sent again.
func (s *Server) noteTaskText(ctx context.Context, event, repo string, p *webhookPayload) error {
	if event != "issues" || repo == "" || p.Issue == nil || p.Issue.PullRequest != nil || p.Issue.Number <= 0 ||
		s.Router == nil || s.Router.TaskTexts == nil {
		return nil
	}
	cfg, cfgErr := s.Router.ConfigOf(repo)
	label := ""
	if cfgErr == nil {
		label = cfg.Tasks.Label
	}
	labelled := func() bool {
		for _, l := range p.Issue.Labels {
			if strings.EqualFold(l.Name, label) {
				return true
			}
		}
		return false
	}
	var approve bool
	switch p.Action {
	case "labeled":
		// Only the task label, known to be it, approves.
		if cfgErr != nil || p.Label == nil || !strings.EqualFold(p.Label.Name, label) {
			return nil
		}
		approve = true
	case "opened":
		if cfgErr != nil || !labelled() {
			return nil
		}
		approve = true
	case "edited":
		if p.Changes == nil || p.Changes.Body == nil {
			return nil // the text didn't change
		}
		// While the settings can't be read, any issue counts as a task:
		// an edit is held rather than missed.
		if cfgErr == nil && !labelled() {
			return nil
		}
	default:
		return nil
	}
	by := ""
	if p.Sender != nil {
		by = strings.TrimSpace(p.Sender.Login)
	}
	if p.Action == "edited" && s.ownApprovedEdit(ctx, repo, by, p.Issue.Number, p.Issue.Body) {
		return nil // Mergepace's own After: line, approved as it wrote it (release_asks.go)
	}
	writer, known := false, false
	if by != "" {
		writer, _, known = s.writeAccess(ctx, repo, by)
	}
	task := "#" + strconv.Itoa(p.Issue.Number)
	hostAt := issueTime(p.Issue.UpdatedAt, time.Time{})
	at := hostAt
	if at.IsZero() {
		at = s.Now()
	}
	switch {
	case known && writer:
		// hostAt, the git host's time of the text approved, is zero when
		// the delivery has none: the router then holds a listed text that
		// differs rather than compare it with the server's clock (#5503).
		return s.Router.TaskTexts.ApproveTaskText(ctx, repo, task, route.TextKey(p.Issue.Body), by, at, hostAt)
	case approve:
		// A label added, or an issue opened, by someone without write
		// access (or whose access can't be read) approves nothing.
		return nil
	default:
		s.Log.Info("webhook: a task's text was edited by someone without write access, or whose access can't be read; it is held", "repo", repo, "task", task)
		return s.Router.TaskTexts.HoldTaskText(ctx, repo, task, by, at)
	}
}

// issueTime is an issue's updated_at from a delivery (when the label or
// edit happened), or def when it is missing or can't be read.
func issueTime(raw json.RawMessage, def time.Time) time.Time {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return def
	}
	t, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return def
	}
	return t
}

// ownApprovedEdit reports whether by is Mergepace's own App and body is
// task number's approved text: an edit Mergepace made and approved itself
// (addAfterLine), which holds nothing. Unknown: false.
func (s *Server) ownApprovedEdit(ctx context.Context, repo, by string, number int, body string) bool {
	app := s.appAgentLogin(ctx)
	if app == "" || !strings.EqualFold(by, app) || s.Router == nil || s.Router.TaskTexts == nil {
		return false
	}
	task := "#" + strconv.Itoa(number)
	saved, err := s.Router.TaskTexts.TaskTexts(ctx, repo, []string{task})
	return err == nil && !saved[task].Held && saved[task].Approved == route.TextKey(body)
}
