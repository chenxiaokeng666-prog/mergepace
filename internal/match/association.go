package match

import "strings"

// Standing is what an author association (the code host's word for how an
// account relates to a repository: GitHub's author_association) says about
// write access before any permission lookup. It only orders and spares
// lookups: nobody counts as a writer from it alone, except where a caller's
// design says Listed does (a task's author). The order is the lookup
// order: a smaller Standing is looked up first.
type Standing int

const (
	// Listed: the repository's owner, a member of its organization or a
	// collaborator (OWNER, MEMBER, COLLABORATOR).
	Listed Standing = iota
	// Contributor: someone who committed here (CONTRIBUTOR). A member
	// whose organization membership is private shows as one to tokens
	// that can't see private memberships (#524), so they can write.
	Contributor
	// Unknown: no association, or one this list doesn't know. The host
	// didn't say, so it is looked up (fail closed).
	Unknown
	// Outsider: never committed here and not listed (NONE, FIRST_TIMER,
	// FIRST_TIME_CONTRIBUTOR, MANNEQUIN). Most have no write access, but
	// a writer can show as one too (#524).
	Outsider
)

// StandingOf reads association a, without regard to case or spaces around
// it.
func StandingOf(a string) Standing {
	switch strings.ToUpper(strings.TrimSpace(a)) {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return Listed
	case "CONTRIBUTOR":
		return Contributor
	case "NONE", "FIRST_TIMER", "FIRST_TIME_CONTRIBUTOR", "MANNEQUIN":
		return Outsider
	}
	return Unknown
}
