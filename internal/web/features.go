package web

import (
	"fmt"
	"log/slog"
	"strings"
)

// Feature is an optional feature of this server that is off, and why.
// Features turn off without a word when a setting or a store part is
// missing (#2970), so Mergepace says so at start (logOffFeatures), on the
// server admin page, and, for the ones a hosted server needs, in /readyz.
type Feature struct {
	// Name is what the feature does, in plain words ("approval keys for
	// reviewer runs").
	Name string
	// Singular: Name is one thing ("CI sign-in"), so it "is off", not "are".
	Singular bool
	// Why says what is missing, and what to do about it.
	Why string
	// NeededHosted: the hosted server (MERGEPACE_HOSTED=1) needs it, so
	// while it is off /readyz fails and a deploy never takes traffic.
	NeededHosted bool
}

// Sentence is "<name> are off: <why>" ("is off" for a singular name).
func (f Feature) Sentence() string {
	verb := " are off: "
	if f.Singular {
		verb = " is off: "
	}
	return f.Name + verb + f.Why
}

// String is "<name>: <why>".
func (f Feature) String() string { return f.Name + ": " + f.Why }

// featuresOff lists the optional features that are off on this server,
// each with why. It changes nothing (it never starts the CI sign-in
// checker), so it is safe to ask at any time.
func (s *Server) featuresOff() []Feature {
	var off []Feature
	if s.Tokens == nil {
		off = append(off, Feature{Name: "agent keys", NeededHosted: true,
			Why: "MERGEPACE_TOKEN_KEY isn't set; set it and restart the server"})
	}
	// CI sign-in needs the code host's identity token checker, the launchers'
	// database and the token key. ciDeps runs at most once and only builds
	// the checker, so asking here starts nothing, and it is safe next to a
	// first CI sign-in (the fields are written under its Once).
	jobs, logins := s.ciDeps()
	const noLogins = "the launcher store has no CI sign-in store; set DATABASE_URL and restart the server"
	var ci []string
	if s.Tokens == nil {
		ci = append(ci, "MERGEPACE_TOKEN_KEY isn't set; set it and restart the server")
	}
	if jobs == nil {
		ci = append(ci, s.ciJobsWhy())
	} else if logins == nil {
		ci = append(ci, noLogins)
	}
	if len(ci) > 0 {
		off = append(off, Feature{Name: "CI sign-in", Singular: true, NeededHosted: true, Why: strings.Join(ci, "; ")})
	}
	if logins == nil {
		off = append(off, Feature{Name: "approval keys for reviewer runs", NeededHosted: true, Why: noLogins})
	}
	return off
}

// ciJobsWhy says why the identity token checker is missing.
func (s *Server) ciJobsWhy() string {
	var missing []string
	if s.GitHub == nil {
		missing = append(missing, "a code host connection (GITHUB_API_URL, or GITHUB_TOKEN)")
	}
	if s.App == nil {
		missing = append(missing, "the GitHub App (MERGEPACE_APP_ID and its key)")
	}
	if strings.TrimSpace(s.PublicURL) == "" {
		missing = append(missing, "MERGEPACE_PUBLIC_URL")
	}
	if len(missing) > 0 {
		return "this server needs " + strings.Join(missing, " and ") + "; set them and restart the server"
	}
	return "the code host has no identity token issuer this server knows; check GITHUB_API_URL points at a code host that issues them, then restart the server"
}

// hostedFeaturesProblem is /readyz's answer on a hosted server: one line
// naming the features it needs that are off, or "" when none is (and
// always "" on a server that isn't hosted).
func (s *Server) hostedFeaturesProblem() string {
	if !s.Hosted {
		return ""
	}
	var parts []string
	for _, f := range s.featuresOff() {
		if f.NeededHosted {
			parts = append(parts, f.String())
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return fmt.Sprintf("not ready: the hosted server needs features that are off: %s", strings.Join(parts, "; "))
}

// LogOffFeatures logs one warning for each feature that is off, with why.
// serve calls it once at start, after the server is set up.
func (s *Server) LogOffFeatures(log *slog.Logger) {
	for _, f := range s.featuresOff() {
		log.Warn(f.Sentence(), "feature", f.Name, "hosted_needs_it", f.NeededHosted)
	}
}
