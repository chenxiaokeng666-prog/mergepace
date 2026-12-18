package settings

// Pause and Resume per agent (UI design, "Decided": "Agents: Pause and
// Resume only. A paused agent gets no new tasks."; #273). A repository
// keeps a list of paused agents by stable name (agentname.Stable), so
// pausing "octo/builder" also pauses "octo/builder-s-7f3c" (#68). Like
// Paused, the list only ever gets looser through a person: Set keeps the
// saved list, ResetKeeping keeps it, and two server copies merge it per
// agent (mergeAgentPauses): an agent paused on either stays paused, and a
// resume stands unless the other copy paused that agent again.
//
// An agent is also its access key and its launcher (UI design, Agents,
// "Pause by a fixed identity"; #1335): a pause keeps the ID of the key the
// agent last used (Key) and the launcher it paused (Launcher), so an agent
// on its own key can't get around a pause by changing its name. Both ride
// along with their entry, so they merge the stricter way as the names do.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/agentname"
)

// Limits on the paused agents list.
const (
	// MaxPausedAgents is the most agents one repository can have paused.
	MaxPausedAgents = 200
	// MaxPausedAgentName is the longest agent name kept: a login, "/" and
	// a session's own name.
	MaxPausedAgentName = 150
)

// AgentPause is one paused agent: its stable name, who paused it and when.
type AgentPause struct {
	// Name is the agent's stable name (agentname.Stable): trimmed, in
	// lower case, without a start ID.
	Name  string    `json:"name"`
	By    string    `json:"by"`
	Since time.Time `json:"since"`
	// Key is the ID (nonce) of the access key the agent last used when it
	// was paused, never the key itself: every agent on that key is paused
	// too (KeyPaused). "" when it used none.
	Key string `json:"key,omitempty"`
	// Launcher is the ID of the launcher this pause paused (its starts in
	// this repository stop); Resume resumes it once no other pause holds
	// it. "" when the agent has no launcher, or its launcher was paused
	// already (then it stays as it was).
	Launcher string `json:"launcher,omitempty"`
}

// MaxPauseID is the longest key or launcher ID a pause keeps; a longer one
// isn't kept (it can't be a real ID).
const MaxPauseID = 100

// ErrTooManyPausedAgents refuses pausing one more agent once
// MaxPausedAgents are paused.
var ErrTooManyPausedAgents = fmt.Errorf("%d agents are paused in this repository, the most it can have. Resume one you no longer need paused, then try again.", MaxPausedAgents)

// AgentPaused is agent's pause in this repository, compared by stable name
// (agentname.Stable), or nil when it isn't paused.
func (st Settings) AgentPaused(agent string) *AgentPause {
	return st.pausedByName(agentname.Stable(agent))
}

// KeyPaused is the pause that holds the access key with ID key in this
// repository (the first one saved), or nil: key "" is never paused.
func (st Settings) KeyPaused(key string) *AgentPause {
	if key == "" {
		return nil
	}
	for i := range st.PausedAgents {
		if st.PausedAgents[i].Key == key {
			p := st.PausedAgents[i]
			return &p
		}
	}
	return nil
}

// LauncherHeld reports whether a pause in this repository holds the
// launcher with ID id.
func (st Settings) LauncherHeld(id string) bool {
	return st.LauncherHolder(id) != nil
}

// LauncherHolder is the pause in this repository that holds the launcher
// with ID id (the first one saved), or nil: id "" is never held.
func (st Settings) LauncherHolder(id string) *AgentPause {
	if id == "" {
		return nil
	}
	for i := range st.PausedAgents {
		if st.PausedAgents[i].Launcher == id {
			p := st.PausedAgents[i]
			return &p
		}
	}
	return nil
}

// pausedByName is the pause saved under name exactly (already stable), or
// nil. A saved name is stable already, so it's never made stable again: a
// name such as "fix-s-cafe" would lose a second start ID-like ending.
func (st Settings) pausedByName(name string) *AgentPause {
	if name == "" {
		return nil
	}
	for i := range st.PausedAgents {
		if st.PausedAgents[i].Name == name {
			p := st.PausedAgents[i]
			return &p
		}
	}
	return nil
}

// savedAgentName is a saved pause's name cleaned for reading, without
// making it stable again (see pausedByName).
func savedAgentName(name string) string {
	return strings.ToLower(strings.TrimSpace(cleanText(name, len(name))))
}

// PauseAgent pauses agent (by its stable name) in st, by who at now. An
// agent already paused stays as it was (changed false). It refuses an
// empty or too long name, and one more agent beyond MaxPausedAgents.
func (st *Settings) PauseAgent(agent, who string, now time.Time) (changed bool, err error) {
	return st.PauseAgentWith(agent, who, now, "", "")
}

// PauseAgentWith is PauseAgent that also keeps the agent's access key ID
// (key) and the launcher the pause paused (launcher); see AgentPause. An
// agent already paused keeps its saved pause as it is.
func (st *Settings) PauseAgentWith(agent, who string, now time.Time, key, launcher string) (changed bool, err error) {
	key, launcher = cleanPauseID(key), cleanPauseID(launcher)
	name := agentname.Stable(cleanText(agent, len(agent)))
	switch {
	case name == "" || len(name) > MaxPausedAgentName:
		return false, fmt.Errorf("Pick an agent to pause: a name of 1 to %d characters.", MaxPausedAgentName)
	case st.pausedByName(name) != nil:
		return false, nil
	case len(st.PausedAgents) >= MaxPausedAgents:
		return false, ErrTooManyPausedAgents
	}
	st.PausedAgents = append(slices.Clone(st.PausedAgents), AgentPause{Name: name, By: cleanText(who, MaxPauseBy), Since: now.UTC(), Key: key, Launcher: launcher})
	return true, nil
}

// HoldLauncher makes the pause saved for agent (by its stable name) hold
// the launcher with ID id, when that pause holds no launcher yet, and
// reports whether it changed anything. Two Pause presses at once can save
// the agent's pause without its launcher (the second press found the
// launcher paused already, before the first had saved); the press that
// paused the launcher then puts it on that pause instead of resuming the
// launcher, so the pause never holds less than both presses asked for.
func (st *Settings) HoldLauncher(agent, id string) bool {
	id = cleanPauseID(id)
	name := agentname.Stable(cleanText(agent, len(agent)))
	if id == "" || name == "" {
		return false
	}
	i := slices.IndexFunc(st.PausedAgents, func(p AgentPause) bool { return p.Name == name })
	if i < 0 || st.PausedAgents[i].Launcher != "" {
		return false
	}
	st.PausedAgents = slices.Clone(st.PausedAgents)
	st.PausedAgents[i].Launcher = id
	return true
}

// FillPauseKey puts the access key ID key on the pause saved for agent (by
// its stable name) when that pause keeps no key yet, and reports whether
// it changed anything. A pause saved before pauses kept keys (#1335) gets
// the key on the agent's next call, so from then on every name on that
// key is held too: stricter only, a key already kept is never replaced.
func (st *Settings) FillPauseKey(agent, key string) bool {
	key = cleanPauseID(key)
	name := agentname.Stable(cleanText(agent, len(agent)))
	if key == "" || name == "" {
		return false
	}
	i := slices.IndexFunc(st.PausedAgents, func(p AgentPause) bool { return p.Name == name })
	if i < 0 || st.PausedAgents[i].Key != "" {
		return false
	}
	st.PausedAgents = slices.Clone(st.PausedAgents)
	st.PausedAgents[i].Key = key
	return true
}

// cleanPauseID is a key or launcher ID as a pause keeps it: trimmed, and
// "" when it is too long or has control characters.
func cleanPauseID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > MaxPauseID || cleanText(id, len(id)) != id {
		return ""
	}
	return id
}

// ResumeAgent takes agent off st's paused list: the pause saved under
// exactly that name (as the Agents page lists it), or else under its stable
// name. An agent that isn't paused changes nothing.
func (st *Settings) ResumeAgent(agent string) (was *AgentPause) {
	name := savedAgentName(agent)
	i := slices.IndexFunc(st.PausedAgents, func(p AgentPause) bool { return p.Name == name })
	if i < 0 {
		name = agentname.Stable(cleanText(agent, len(agent)))
		i = slices.IndexFunc(st.PausedAgents, func(p AgentPause) bool { return p.Name == name })
	}
	if name == "" || i < 0 {
		return nil
	}
	p := st.PausedAgents[i]
	st.PausedAgents = slices.Delete(slices.Clone(st.PausedAgents), i, i+1)
	if len(st.PausedAgents) == 0 {
		st.PausedAgents = nil
	}
	return &p
}

// RestorePause puts p back on st's paused list as it was, after a resume
// that couldn't be finished (its launcher couldn't be resumed), unless the
// agent was paused again meanwhile. It may go over MaxPausedAgents, as a
// merge may (validateAgentPauses): putting a pause back is stricter.
func (st *Settings) RestorePause(p AgentPause) bool {
	if p.Name == "" || st.pausedByName(p.Name) != nil {
		return false
	}
	st.PausedAgents = append(slices.Clone(st.PausedAgents), p)
	return true
}

// cleanAgentPauses makes a saved list readable without dropping a pause
// (fail closed): text is cut or cleared of control
// characters, and a name listed twice is kept once (its first entry).
// Saved names are already stable (PauseAgent): they're trimmed and lower
// cased only, never made stable again (see pausedByName).
func cleanAgentPauses(list []AgentPause) []AgentPause {
	if len(list) == 0 {
		return nil
	}
	out := make([]AgentPause, 0, len(list))
	for _, p := range list {
		p.Name = savedAgentName(p.Name)
		p.By = cleanText(p.By, MaxPauseBy)
		// An ID that can't be real is kept as written but cut: the
		// pause itself stays (fail closed), though a cut ID matches no
		// key or launcher.
		p.Key = cleanText(p.Key, MaxPauseID)
		p.Launcher = cleanText(p.Launcher, MaxPauseID)
		if slices.ContainsFunc(out, func(o AgentPause) bool { return o.Name == p.Name }) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// validateAgentPauses checks the paused agents list. It doesn't check
// MaxPausedAgents: PauseAgent holds the bound when a person pauses, and two
// server copies that each paused an agent at once may merge to a few more
// (unionAgentPauses). A stricter merge must never make the row invalid, or
// Rebase would fall back to the other copy's row and drop this copy's
// pauses, "Pause everything" included (nothing gets looser silently).
func validateAgentPauses(list []AgentPause) error {
	for _, p := range list {
		if p.Name == "" || len(p.Name) > MaxPausedAgentName {
			return fmt.Errorf("A paused agent's name must be 1 to %d characters. Resume it, then pause it again.", MaxPausedAgentName)
		}
	}
	return nil
}

// addedAgentPauses are the entries of mine whose names base doesn't
// have: the agents paused here.
func addedAgentPauses(base, mine []AgentPause) []AgentPause {
	var out []AgentPause
	for _, p := range mine {
		if !slices.ContainsFunc(base, func(b AgentPause) bool { return b.Name == p.Name }) {
			out = append(out, p)
		}
	}
	return out
}

// onlyAgentsAdded reports whether after has every agent before has paused,
// and at least one more: a change that only pauses agents.
func onlyAgentsAdded(before, after []AgentPause) bool {
	for _, p := range before {
		if !slices.ContainsFunc(after, func(a AgentPause) bool { return a.Name == p.Name }) {
			return false
		}
	}
	return len(addedAgentPauses(before, after)) > 0
}

// pausedHere are the entries of mine that base doesn't have exactly
// (same Name, By, Since, Key and Launcher): the agents paused here,
// including an agent resumed here and then paused again, and a pause that
// got its launcher (HoldLauncher) or key (FillPauseKey) here. Compared by
// name only, that new pause would be lost when the other copy resumed the
// agent, and the launcher or key put on it would be lost to the other
// copy's entry.
func pausedHere(base, mine []AgentPause) []AgentPause {
	var out []AgentPause
	for _, p := range mine {
		if !slices.ContainsFunc(base, func(b AgentPause) bool {
			return samePause(b, p) && b.Key == p.Key && b.Launcher == p.Launcher
		}) {
			out = append(out, p)
		}
	}
	return out
}

// samePause reports whether a and b are the same pause of the same agent.
// A Since that lost precision on the way through the database compares
// unequal, which fails safe: the pause counts as made here and stays.
func samePause(a, b AgentPause) bool {
	return a.Name == b.Name && a.By == b.By && a.Since.Equal(b.Since)
}

// unionAgentPauses is theirs plus the entries of more whose names theirs
// doesn't have: the stricter of two lists. For a name both have, theirs'
// entry is kept, with the Key and Launcher of more's entry where theirs'
// has none (a launcher put on the pause by HoldLauncher, a key by
// FillPauseKey), so the pause never holds less than either copy's. It may
// go over MaxPausedAgents (see validateAgentPauses); PauseAgent then
// refuses more until enough are resumed.
func unionAgentPauses(theirs, more []AgentPause) []AgentPause {
	out, copied := theirs, false
	for _, m := range more {
		i := slices.IndexFunc(out, func(t AgentPause) bool { return t.Name == m.Name })
		if i < 0 || (out[i].Key != "" || m.Key == "") && (out[i].Launcher != "" || m.Launcher == "") {
			continue
		}
		if !copied {
			out, copied = slices.Clone(theirs), true
		}
		if out[i].Key == "" {
			out[i].Key = m.Key
		}
		if out[i].Launcher == "" {
			out[i].Launcher = m.Launcher
		}
	}
	if add := addedAgentPauses(out, more); len(add) > 0 {
		out = append(slices.Clone(out), add...)
	}
	return out
}

// mergeAgentPauses merges two copies' changes to the paused agents, each
// made from base, per agent: theirs, minus the agents resumed here (in base,
// not in mine), plus the agents paused here (pausedHere: a re-pause made
// here counts, and theirs' entry wins when theirs has that name). A resume made here takes off
// only the pause it resumed: if theirs paused that agent again since (a
// different pause than base's), that newer pause stays (nothing gets looser
// that wasn't asked for).
func mergeAgentPauses(base, mine, theirs []AgentPause) []AgentPause {
	resumed := addedAgentPauses(mine, base) // in base, not in mine
	out := theirs
	if len(resumed) > 0 {
		out = slices.DeleteFunc(slices.Clone(theirs), func(t AgentPause) bool {
			return slices.ContainsFunc(resumed, func(r AgentPause) bool { return samePause(r, t) })
		})
		if len(out) == 0 {
			out = nil
		}
	}
	return unionAgentPauses(out, pausedHere(base, mine))
}
