package route

import (
	"context"
	"errors"
)

// RepoFiles is the optional part of a code host's adapter that reads one
// file of a repository, for the settings a repository keeps in its own
// .mergepace.yml (today only alerts.issue). Values are plain, so another
// code host is a new adapter.
type RepoFiles interface {
	// DefaultHead gives the repository's default branch and the commit at
	// its head, so a file is read again only when that branch moved.
	DefaultHead(ctx context.Context, owner, name string) (branch, head string, err error)
	// ReadFile reads path at ref; found is false when there is no such
	// file (not an error).
	ReadFile(ctx context.Context, owner, name, ref, path string) (body []byte, found bool, err error)
}

// StatusIssueWriter is the optional part of a code host's adapter that
// keeps the status issue (docs/design/ui, "When you're away"): one issue
// per repository that Mergepace itself opened, found by its title. It
// writes to the repository, so it is used only where the repository turned
// the status issue on. Values are plain, so another code host is a new
// adapter.
type StatusIssueWriter interface {
	// FindIssue finds the newest issue with exactly this title that
	// Mergepace itself opened (open or closed). number is 0 when there is
	// none. An issue someone else opened is never returned, whatever its
	// title.
	FindIssue(ctx context.Context, owner, name, title string) (number int, open bool, body string, err error)
	// CreateIssue opens an issue and returns its number.
	CreateIssue(ctx context.Context, owner, name, title, body string) (number int, err error)
	// EditIssue sets an issue's body and opens or closes it.
	EditIssue(ctx context.Context, owner, name string, number int, body string, open bool) error
}

// The ways a code host refuses a write, as an adapter's errors say them
// (an error with a NotAllowed or IssuesOff method returning true).
var (
	// ErrNotAllowed: Mergepace lacks the permission (on GitHub, "Issues:
	// write").
	ErrNotAllowed = errors.New("the code host doesn't allow Mergepace to do this")
	// ErrIssuesOff: the repository has issues turned off.
	ErrIssuesOff = errors.New("issues are turned off on this repository")
)

// WriteRefusal says why a code host refused err: ErrNotAllowed,
// ErrIssuesOff, or nil when err is something else (worth trying again).
func WriteRefusal(err error) error {
	var na interface{ NotAllowed() bool }
	if errors.Is(err, ErrNotAllowed) || errors.As(err, &na) && na.NotAllowed() {
		return ErrNotAllowed
	}
	var off interface{ IssuesOff() bool }
	if errors.Is(err, ErrIssuesOff) || errors.As(err, &off) && off.IssuesOff() {
		return ErrIssuesOff
	}
	return nil
}
