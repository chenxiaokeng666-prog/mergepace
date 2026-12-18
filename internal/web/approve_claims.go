package web

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/mergepace/mergepace/internal/agentname"
	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

// sameAgent compares agent names the way claims and approvals both use them
// (agentname.Same): equal under Unicode case folding, as before, or once the
// start ID a run Mergepace started carries ("builder-a-s-7f3c") is left
// out. Stricter, never looser: every pair that matched before still does,
// a session that claimed a task under one start ID can't approve under
// another, and two runs of one reviewer name count as one reviewer.
func sameAgent(a, b string) bool { return agentname.Same(a, b) }

// sameRun says whether agent names a and b carry the same start ID
// (launcher.StartIDFromAgent, "reviewer-s-1111aaaa" and
// "reviewer-2-s-1111aaaa"), and names it: one run Mergepace started, so one
// reviewer, whatever names or access keys it approves through (#2792).
// Names without a start ID are never the same run.
func sameRun(a, b string) (startID string, ok bool) {
	_, ra, okA := launcher.StartIDFromAgent(strings.TrimSpace(a))
	_, rb, okB := launcher.StartIDFromAgent(strings.TrimSpace(b))
	if !okA || !okB || !strings.EqualFold(ra, rb) {
		return "", false
	}
	return ra, true
}

// claimedIn says whether agent ever took a claim in repo, under any start
// ID (sameAgent): claims held now, recent events, and the saved event log
// (required: without it, the answer is an error, never "no": errNoDatabase
// on a server without a database, errNoHistory when it can't be read).
func (s *Server) claimedIn(ctx context.Context, repo, agent string) (bool, error) {
	if s.Router != nil {
		for _, l := range s.Router.Leases.Active(repo, s.Now()) {
			if sameAgent(l.Agent, agent) {
				return true, nil
			}
		}
	}
	for _, e := range s.Events.Recent(repo, 2000) {
		if e.Kind == events.ClaimGranted && sameAgent(e.Agent, agent) {
			return true, nil
		}
	}
	if s.AgentClaimed == nil {
		return false, errNoDatabase
	}
	yes, err := s.AgentClaimed(ctx, repo, strings.TrimSpace(agent))
	if err != nil {
		if s.approveLimits().history.allow(repo, s.Now()) {
			s.Log.Warn("claim history unavailable; approvals through Mergepace don't count", "repo", repo, "err", err)
		}
		return false, errNoHistory
	}
	return yes, nil
}

// claimedUnder is claimedIn for an approving session's stored name. A name
// with an owner ("rev/b1") also counts the claims of its bare name ("b1"):
// claims made through the API keep the name as typed, while approvals
// through the API are stored under the access key's maker. So a session
// that claims tasks as "b1" can't approve, or keep counting, as "rev/b1".
// A name carrying a start ID (launcher.StartIDFromAgent, "reviewer-s-1111")
// also counts the claims of every name carrying the same start ID, under
// any key or connector account (startClaimed, #2857): one run Mergepace
// started is one agent, as sameRun counts its approvals, so a run that
// claims as "builder-s-1111" can't approve as "reviewer-s-1111"; run then
// names that start. Names without a start ID are checked as before.
// Stricter, never looser: any session claiming "b1" voids "<owner>/b1".
func (s *Server) claimedUnder(ctx context.Context, repo, agent string) (claimed bool, run string, err error) {
	claimed, err = s.claimedIn(ctx, repo, agent)
	if err != nil || claimed {
		return claimed, "", err
	}
	// A launcher's own name (agentname.OfLauncher, #2879) also counts the
	// claims of the name without it, the name its run typed.
	if plain := agentname.Plain(agent); plain != strings.TrimSpace(agent) {
		if claimed, run, err = s.claimedUnder(ctx, repo, plain); err != nil || claimed {
			return claimed, run, err
		}
	}
	if _, bare, ok := strings.Cut(strings.TrimSpace(agent), "/"); ok && strings.TrimSpace(bare) != "" {
		if claimed, err = s.claimedIn(ctx, repo, bare); err != nil || claimed {
			return claimed, "", err
		}
	}
	_, id, ok := launcher.StartIDFromAgent(strings.TrimSpace(agent))
	if !ok {
		return false, "", nil
	}
	id = strings.ToLower(strings.TrimSpace(id))
	if claimed, err = s.runClaimedIn(ctx, repo, id); err != nil || !claimed {
		return false, "", err
	}
	return true, id, nil
}

// runClaimedIn is startClaimed for claimedUnder: whether any agent name
// carrying start ID id took a claim in repo, under any key or connector
// account (#2857). It reads claims held now and recent events, then the
// saved event log (StartReader.StartClaimed); one that can't be read is
// refused, try again (fail closed), as startNameRefusal does. The saved
// log is read through the launcher store, which a server with a database
// always has as a StartReader (set with AgentClaimed); a server without
// one has no saved log, and claimedIn has already refused there
// (errNoDatabase), so a store that isn't a StartReader adds no saved
// claims to read.
func (s *Server) runClaimedIn(ctx context.Context, repo, id string) (bool, error) {
	if _, ok := s.Launch.Store.(StartReader); !ok {
		return s.startClaimedRecently(repo, id), nil
	}
	yes, err := s.startClaimed(ctx, repo, id)
	if err != nil {
		if s.approveLimits().history.allow(repo, s.Now()) {
			s.Log.Warn("couldn't read the claims of the start an approval's agent name names; the approval is refused until they can be read", "repo", repo, "start", id, "err", err)
		}
		return false, &approveError{fmt.Sprintf("Mergepace can't read which tasks start %s claimed just now (your agent name ends with its ID), so it can't take the approval. Try again in a minute.", id)}
	}
	return yes, nil
}

// keyClaimedIn says whether the key with nonce (the key the self-review
// rule counts an approval's key as: approvals.Approval.SelfKey,
// binding.self; a setup group's keys share it, #654) ever took a claim in
// repo, under any name (#520): claims held now, recent
// events, and the saved event log (KeyClaimed). A bound key is one
// identity: a key that claims tasks as "builder-1" can't approve as
// "reviewer-1". Another key of the same person isn't blocked by it. The
// server-wide access key ("shared") and a connector account
// ("account:<id>", #1633) are keys the same way: their claims record them
// as holder (ClaimEvent); claims saved before that have no holder, and
// count for them by maker (claimLegacyMatch). As with claimedIn, a saved
// log that is missing (no KeyClaimed: errNoDatabase) or unreadable
// (errNoHistory) is an error, never "no": fail closed.
func (s *Server) keyClaimedIn(ctx context.Context, repo, nonce string) (bool, error) {
	nonce = strings.TrimSpace(nonce)
	if nonce == "" {
		return false, nil
	}
	if s.Router != nil {
		for _, l := range s.Router.Leases.Active(repo, s.Now()) {
			if s.holderKey(l.Holder) == nonce {
				return true, nil
			}
		}
	}
	for _, e := range s.Events.Recent(repo, 2000) {
		if e.Kind == events.ClaimGranted && (e.Holder == nonce || claimLegacyMatch(e, nonce)) {
			return true, nil
		}
	}
	if s.KeyClaimed == nil {
		return false, errNoDatabase
	}
	yes, err := s.KeyClaimed(ctx, repo, nonce)
	if err != nil {
		if s.approveLimits().history.allow(repo, s.Now()) {
			s.Log.Warn("claim history unavailable; approvals through Mergepace don't count", "repo", repo, "err", err)
		}
		return false, errNoHistory
	}
	return yes, nil
}

// claimLegacyMatch says whether claim event e, saved before connector and
// server-wide key claims recorded their holder (#1633: holder ""), may have
// been made by key: for a connector account ("account:<id>"), a claim with
// that maker; for the server-wide access key, a claim with no maker.
// Stricter, never looser: such an old claim of any other key also blocks.
// store.DB.KeyClaimed matches the saved log the same way.
func claimLegacyMatch(e events.Event, key string) bool {
	if e.Holder != "" {
		return false
	}
	if key == approvals.SharedToken {
		return e.MakerID == 0
	}
	id, ok := accountHolderID(key)
	return ok && e.MakerID == id
}

// accountHolderID is the GitHub account ID in a connector holder
// "account:<id>" (lease.AccountHolder), and whether h is one.
func accountHolderID(h string) (int64, bool) {
	rest, ok := strings.CutPrefix(h, "account:")
	if !ok {
		return 0, false
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
