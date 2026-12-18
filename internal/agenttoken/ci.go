package agenttoken

import "time"

// CIJob is what a CI job's identity token says about the job, checked
// offline by its code host's adapter (docs/design/launch, "CI jobs sign in
// to Mergepace without a key"). Only the adapter knows its issuer's claim
// names; the core sees these.
type CIJob struct {
	// TokenID names the token for the one-exchange rule (its issuer and
	// its own ID); Expires is when the token stops working.
	TokenID string
	Expires time.Time
	// Host is the code host the IDs belong to; RepoID and OwnerID the
	// job's repository and its owner by stable ID, never by name.
	Host, RepoID, OwnerID string
	// RunID is the CI run the job belongs to.
	RunID string
	// ByMergepace: the run was started by Mergepace (its code host
	// account) and isn't a re-run someone started by hand.
	ByMergepace bool
	// Workflow is the run's workflow file (its name) and Branch the branch
	// it came from; empty when the token doesn't say so in a form the
	// adapter accepts.
	Workflow, Branch string
}

// CIRepo is a repository as its code host shows it now: its stable ID,
// its owner's ID and its default branch.
type CIRepo struct {
	Host, ID, OwnerID, DefaultBranch string
}

// CIError is a CI sign-in check that refused or couldn't decide, in plain
// words for the job's log (never the token). A code host adapter returns
// it, so the core needs none of the adapter's errors.
type CIError struct {
	Msg string
	// TryLater: the check couldn't decide now (e.g. the issuer's keys
	// couldn't be read); the same token may work in a minute.
	TryLater bool
	// NoRepo: the code host doesn't show the repository (gone, or the app
	// isn't installed on it).
	NoRepo bool
}

func (e *CIError) Error() string { return e.Msg }
