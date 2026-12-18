package web

import (
	"context"
	"errors"
	"net/http"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/settings"
)

// editBlock is why a person can't change a repository's settings now, so
// the pages say the true reason. It changes only words: canEdit, mayEdit
// and every save decide as before.
type editBlock int

const (
	editOK         editBlock = iota // nothing blocks it
	editNotAdmin                    // the admin check answered no
	editUnanswered                  // the admin check couldn't be answered
	editNotLoaded                   // the settings didn't load
)

// whyNotEdit says why a person can't change repo's settings now. canEdit is
// the answer the page was drawn with and settingsErr the error from reading
// the settings (nil when they loaded). err is the admin check's error: nil
// when it answered, whatever the answer.
func (s *Server) whyNotEdit(ctx context.Context, r *http.Request, repo string, canEdit bool, settingsErr error) (editBlock, error) {
	if !canEdit {
		if _, err := s.editAccess(ctx, r, repo, false); err != nil {
			return editUnanswered, err
		}
		return editNotAdmin, nil
	}
	if settingsStop(settingsErr) && !errors.Is(settingsErr, settings.ErrNoRepoID) {
		return editNotLoaded, settingsErr
	}
	return editOK, nil
}

// editNote is the sentence for a block that isn't "not an admin" (that one
// keeps each page's own "Only the repository's admins can …" line): empty
// for editOK and editNotAdmin. While a limit is in force it says when to
// try again; otherwise "in a minute".
func (s *Server) editNote(repo string, b editBlock, err error) string {
	if b != editUnanswered && b != editNotLoaded {
		return ""
	}
	const head = "Settings can't load right now, so they can't be changed. "
	l := s.hostLimit(repo)
	if l == nil {
		l, _ = integration.AsLimit(err)
	}
	if l != nil {
		return head + "Try again after " + l.LimitedUntil().UTC().Format("15:04 UTC") + "."
	}
	return head + "Try again in a minute."
}

// settingsProblem is the red box for settings that can't be read: err's
// words, except that while a limit is in force on the git host, the limit's
// sentence with its reset time replaces "Check that the code host is
// reachable", which isn't the cause then.
func (s *Server) settingsProblem(repo string, err error) string {
	if errors.Is(err, settings.ErrRepoIDUnknown) {
		l := s.hostLimit(repo)
		if l == nil {
			l, _ = integration.AsLimit(err)
		}
		if l != nil {
			return l.LimitText(s.Now())
		}
	}
	return err.Error()
}
