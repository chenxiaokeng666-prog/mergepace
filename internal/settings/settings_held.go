package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/mergerule"
)

// HeldUnreadable is who a pause is by when a server copy holds a
// repository paused because it can't read the repository's saved settings
// (shown as "Paused by …"). It can't be anyone's login, so a pause by it is
// always such a hold.
const HeldUnreadable = "Mergepace: this server copy can't read the saved settings"

// heldRow reports whether r is a hold (a pause by HeldUnreadable) rather
// than a row read from the database.
func heldRow(r savedRow) bool {
	return r.ok && r.st.Paused != nil && r.st.Paused.By == HeldUnreadable
}

// ChangedOnHold reports whether repo's settings changed here and not
// written yet were changed while this copy held it paused (HeldUnreadable)
// because its saved row couldn't be read: Rebase then keeps the saved
// row's value wherever it differs from the hold, and names the changes
// made here that it drops.
func (s *Store) ChangedOnHold(repo string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(repo)
	if _, dirty := s.dirty[k]; !dirty {
		return false
	}
	return heldRow(s.base[k])
}

// baseOf is what mine was changed from: base, or the defaults when there
// was no row to start from.
func (s *Store) baseOf(base savedRow, mine Settings) Settings {
	if base.ok {
		return base.st
	}
	return From(mine.Repo, s.Base)
}

// keepSafety is theirs with the safety settings changed here (from base)
// made the stricter way: a pause (StricterPause at now), the agents paused
// here, a stop after a bad merge that is on, starts paused, the stricter
// mode, and trusted CI statuses removed here. A resume or a looser value
// made here is not kept.
func (s *Store) keepSafety(base savedRow, mine, theirs Settings, now time.Time) Settings {
	b, out := s.baseOf(base, mine), theirs
	if !reflect.DeepEqual(mine.Paused, b.Paused) && mine.Paused != nil {
		out.Paused = StricterPause(mine.Paused, out.Paused, now)
	}
	out.PausedAgents = unionAgentPauses(out.PausedAgents, pausedHere(b.PausedAgents, mine.PausedAgents))
	if !reflect.DeepEqual(mine.MergeStop, b.MergeStop) && mine.MergeStop != nil && mine.MergeStop.Ended.IsZero() &&
		(out.MergeStop == nil || !out.MergeStop.Ended.IsZero()) {
		out.MergeStop = mine.MergeStop
	}
	if CleanMode(mine.Mode) != CleanMode(b.Mode) {
		out.Mode = StricterMode(mine.Mode, out.Mode)
	}
	if mine.StartsPaused != b.StartsPaused && mine.StartsPaused {
		out.StartsPaused = true
	}
	if mine.OnlyKnownAgents != b.OnlyKnownAgents && mine.OnlyKnownAgents {
		out.OnlyKnownAgents = true
	}
	if !reflect.DeepEqual(mine.TrustedStatuses, b.TrustedStatuses) {
		// Pairs removed here stay removed; one added here isn't added.
		out.TrustedStatuses = FewerTrustedStatuses(theirs.TrustedStatuses, mine.TrustedStatuses, s.Base.CI.TrustedStatuses)
	}
	if !same(out, theirs) && mine.UpdatedAt.After(theirs.UpdatedAt) {
		out.UpdatedBy, out.UpdatedAt = mine.UpdatedBy, mine.UpdatedAt
	}
	return out
}

// safetyFields are the settings keepSafety merges the stricter way;
// reapply leaves them as keepSafety made them.
var safetyFields = map[string]bool{"Paused": true, "PausedAgents": true, "MergeStop": true, "Mode": true, "StartsPaused": true, "OnlyKnownAgents": true}

// reapply puts onto fit (which passes Validate) each other setting of want
// (the merge that doesn't), one at a time, keeping each with which fit
// still passes Validate, until none more fits: only the settings that
// conflict are dropped, so e.g. "Mergepace merges" turned off here is kept
// beside a pause (#919).
func reapply(fit, want Settings) Settings {
	t := reflect.TypeOf(fit)
	for changed := true; changed; {
		changed = false
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() || safetyFields[f.Name] || f.Name == "UpdatedAt" || f.Name == "UpdatedBy" {
				continue
			}
			w := reflect.ValueOf(want).Field(i)
			if reflect.DeepEqual(reflect.ValueOf(fit).Field(i).Interface(), w.Interface()) {
				continue
			}
			try := fit
			reflect.ValueOf(&try).Elem().Field(i).Set(w)
			if try.validSaved() == nil {
				fit, changed = try, true
			}
		}
	}
	return fit
}

// droppedFields names (by JSON key) the settings changed here from base
// that out doesn't keep, leaving out those skip names (by field name).
func droppedFields(base, mine, out Settings, skip map[string]bool) []string {
	var names []string
	t := reflect.TypeOf(mine)
	bv, mv, ov := reflect.ValueOf(base), reflect.ValueOf(mine), reflect.ValueOf(out)
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() || f.Name == "UpdatedAt" || f.Name == "UpdatedBy" || skip[f.Name] {
			continue
		}
		m := mv.Field(i).Interface()
		if reflect.DeepEqual(m, bv.Field(i).Interface()) || reflect.DeepEqual(m, ov.Field(i).Interface()) {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			name = f.Name
		}
		names = append(names, name)
	}
	return names
}

// cleanRow is r as adoptLocked would use it for k: none when it doesn't
// pass Validate or isn't k's.
func (s *Store) cleanRow(k string, r savedRow) savedRow {
	if r.ok {
		r.st = r.st.Clean()
		r.ok = key(r.st.Repo) == k && r.st.validSaved() == nil
	}
	if !r.ok {
		return savedRow{}
	}
	return r
}

// merge3 merges mine (changed here from base) with theirs (saved by
// another copy since base), as Rebase says. Without a base (no row when
// the change was made, or the change was made before the database was
// read), each setting changed here from the defaults is kept, and the
// safety settings still take the stricter (a pause: StricterPause at
// now).
func (s *Store) merge3(base, mine, theirs savedRow, now time.Time) savedRow {
	switch {
	case !mine.ok:
		// Cleared here: cleared, unless the other copy changed the row
		// meanwhile (then its change is kept, with its pause).
		if !theirs.ok || (base.ok && reflect.DeepEqual(base.st, theirs.st)) {
			return savedRow{}
		}
		return theirs
	case !theirs.ok:
		// Cleared there (which keeps no pause, mode or stop): the change
		// made here is newer.
		return mine
	}
	b := base.st
	if !base.ok {
		b = From(mine.st.Repo, s.Base)
	}
	out := theirs.st
	ov, bv, mv := reflect.ValueOf(&out).Elem(), reflect.ValueOf(b), reflect.ValueOf(mine.st)
	for i := range ov.NumField() {
		f := ov.Field(i)
		changedHere := !reflect.DeepEqual(mv.Field(i).Interface(), bv.Field(i).Interface())
		// With no row to start from (none saved, or the change was made
		// before the database was read), each setting made here is kept.
		changedThere := base.ok && !reflect.DeepEqual(f.Interface(), bv.Field(i).Interface())
		if f.CanSet() && changedHere && !changedThere {
			f.Set(mv.Field(i))
		}
	}
	if !same(out, theirs.st) && mine.st.UpdatedAt.After(theirs.st.UpdatedAt) {
		// Something of this copy's is kept: who changed it last, when.
		out.UpdatedBy, out.UpdatedAt = mine.st.UpdatedBy, mine.st.UpdatedAt
	}
	// Both changed the same safety setting: the stricter.
	m, t := mine.st, theirs.st
	if !reflect.DeepEqual(m.Paused, b.Paused) && !reflect.DeepEqual(t.Paused, b.Paused) {
		out.Paused = StricterPause(m.Paused, t.Paused, now)
	}
	if !reflect.DeepEqual(m.PausedAgents, b.PausedAgents) && !reflect.DeepEqual(t.PausedAgents, b.PausedAgents) {
		// Both changed the paused agents: merged per agent (theirs, minus
		// the agents resumed here, plus the agents paused here), so a
		// resume made here stands, while every pause made on either copy
		// stays.
		out.PausedAgents = mergeAgentPauses(b.PausedAgents, m.PausedAgents, t.PausedAgents)
	}
	if !reflect.DeepEqual(m.MergeStop, b.MergeStop) && !reflect.DeepEqual(t.MergeStop, b.MergeStop) {
		switch {
		case t.MergeStop != nil && t.MergeStop.Ended.IsZero():
			out.MergeStop = t.MergeStop
		case m.MergeStop != nil && m.MergeStop.Ended.IsZero():
			out.MergeStop = m.MergeStop
		case t.MergeStop != nil:
			out.MergeStop = t.MergeStop
		}
	}
	if CleanMode(m.Mode) != CleanMode(b.Mode) && CleanMode(t.Mode) != CleanMode(b.Mode) {
		out.Mode = StricterMode(m.Mode, t.Mode)
	}
	if m.StartsPaused != b.StartsPaused && t.StartsPaused != b.StartsPaused {
		out.StartsPaused = m.StartsPaused || t.StartsPaused
	}
	if m.OnlyKnownAgents != b.OnlyKnownAgents && t.OnlyKnownAgents != b.OnlyKnownAgents {
		out.OnlyKnownAgents = m.OnlyKnownAgents || t.OnlyKnownAgents
	}
	if !reflect.DeepEqual(m.TrustedStatuses, b.TrustedStatuses) && !reflect.DeepEqual(t.TrustedStatuses, b.TrustedStatuses) {
		// Both changed the trusted CI statuses: only the pairs both keep.
		out.TrustedStatuses = FewerTrustedStatuses(m.TrustedStatuses, t.TrustedStatuses, s.Base.CI.TrustedStatuses)
	}
	return savedRow{out, true}
}

// Adopt uses the row saved in the database for repo (st, or none when ok
// is false), unless repo's settings changed here and aren't written yet,
// or st is a row this copy can't use (ok but not repo's, or failing
// Validate: never taken as none, fail closed): used is false then, and
// memory is left as it is.
func (s *Store) Adopt(repo string, st Settings, ok bool) (used bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(repo)
	if _, dirty := s.dirty[k]; dirty {
		return false
	}
	if ok && !s.cleanRow(k, savedRow{st, true}).ok {
		return false
	}
	if s.adoptLocked(k, st, ok) {
		s.reindexLocked()
		s.ver++
	}
	return true
}

// Sync makes memory what the database holds (rows, by lower-case name),
// apart from settings changed here and not written yet: every server copy
// then uses the settings any copy saved (#919). Rows saved but unreadable
// here (unreadable, by name, from the database read; and rows in rows
// that don't pass Validate) are never taken as "no settings": memory keeps
// what it has for them, so a pause it holds stays (fail closed). It
// reports the repositories whose settings changed (lower-case names,
// sorted), and the repositories left as they are because they changed here
// and aren't written yet.
func (s *Store) Sync(rows map[string]Settings, unreadable []string) (changed, kept []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.dirty {
		kept = append(kept, k)
	}
	skip := make(map[string]bool, len(unreadable))
	for _, k := range unreadable {
		skip[key(k)] = true
	}
	for k, st := range rows {
		if !s.cleanRow(k, savedRow{st, true}).ok {
			skip[k] = true
			continue
		}
		if _, dirty := s.dirty[k]; !dirty && s.adoptLocked(k, st, true) {
			changed = append(changed, k)
		}
	}
	for k := range s.byRepo {
		if _, there := rows[k]; there || skip[k] {
			continue
		}
		if _, dirty := s.dirty[k]; !dirty && s.adoptLocked(k, Settings{}, false) {
			changed = append(changed, k)
		}
	}
	if len(changed) > 0 {
		s.reindexLocked()
		s.ver++
	}
	s.resets = nil // the saved copy has been read; clears made since are dirty
	sort.Strings(changed)
	sort.Strings(kept)
	return changed, kept
}

// adoptLocked sets k's settings to st (none when ok is false, or when st
// doesn't pass Validate); s.mu is held, and the caller reindexes. It
// reports whether they changed.
func (s *Store) adoptLocked(k string, st Settings, ok bool) bool {
	if ok {
		st = st.Clean()
		ok = key(st.Repo) == k && st.validSaved() == nil
	}
	mine, had := s.byRepo[k]
	if !ok {
		if had {
			delete(s.byRepo, k)
		}
		return had
	}
	if had && reflect.DeepEqual(mine, st) {
		return false
	}
	if s.byRepo == nil {
		s.byRepo = map[string]Settings{}
	}
	s.byRepo[k] = st
	warnUnreadable(st)
	return true
}

// warnUnreadable logs a saved merge rule of st holding a file pattern
// Mergepace can't read (kept by validSaved, #1672), each time such a row is
// taken in: that rule lets nothing merge until it is fixed on Rules.
func warnUnreadable(st Settings) {
	if st.Merge == nil {
		return
	}
	var e *mergerule.UnreadablePatternError
	if errors.As(st.Merge.Validate(), &e) {
		slog.Warn("settings: a saved merge rule has a file pattern that can't be read; it lets nothing merge until it is fixed on Rules",
			"repo", st.Repo, "rule", e.Rule, "pattern", e.Pattern)
	}
}

// Safety is the safety settings changed here the stricter way and not
// written yet (PendingSafety): what a copy that can't read a repository's
// saved row still writes onto it (Patch), so a pause it confirmed reaches
// every copy (#919). Zero fields add nothing.
type Safety struct {
	Paused       *Pause
	PausedAgents []AgentPause // only the agents paused here
	MergeStop    *MergeStop   // only when on
	Mode         string       // only when stricter than before the change
	StartsPaused bool
	// OnlyKnownAgents: "Only known agents" turned on here.
	OnlyKnownAgents bool
}

// Empty reports whether sf adds nothing.
func (sf Safety) Empty() bool {
	return sf.Paused == nil && len(sf.PausedAgents) == 0 && sf.MergeStop == nil && sf.Mode == "" && !sf.StartsPaused && !sf.OnlyKnownAgents
}

// PendingSafety is repo's safety settings changed here, the stricter way,
// and not written yet: a pause, the agents paused here, a stop after a bad merge that is on,
// starts paused, and a stricter mode. A resume or a looser value is left
// out: it can't be written onto a row this copy can't read.
func (s *Store) PendingSafety(repo string) Safety {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(repo)
	if _, dirty := s.dirty[k]; !dirty {
		return Safety{}
	}
	mine, ok := s.byRepo[k]
	if !ok {
		return Safety{}
	}
	b := s.baseOf(s.base[k], mine)
	var sf Safety
	if mine.Paused != nil && !reflect.DeepEqual(mine.Paused, b.Paused) {
		sf.Paused = mine.Paused
	}
	sf.PausedAgents = pausedHere(b.PausedAgents, mine.PausedAgents)
	if mine.MergeStop.On() && !reflect.DeepEqual(mine.MergeStop, b.MergeStop) {
		sf.MergeStop = mine.MergeStop
	}
	if ModeRank(mine.Mode) < ModeRank(b.Mode) {
		sf.Mode = CleanMode(mine.Mode)
	}
	sf.StartsPaused = mine.StartsPaused && !b.StartsPaused
	sf.OnlyKnownAgents = mine.OnlyKnownAgents && !b.OnlyKnownAgents
	return sf
}

// sameAgentPauseEntry reports whether a and b are the same pause entry
// in every field Patch writes: the same pause (samePause) holding the same
// key and launcher.
func sameAgentPauseEntry(a, b AgentPause) bool {
	return samePause(a, b) && a.Key == b.Key && a.Launcher == b.Launcher
}

// patchAgentPauses adds more to raws, a row's paused agents as they are
// saved, the stricter way (unionAgentPauses), and is the list to write, or
// ok false when the row already holds it all. Each entry is read on its
// own: one this copy can't read (not a JSON object, or a field of another
// type) is kept byte for byte and stays a pause, and the others are still
// patched. An entry the same in every field Patch writes
// (sameAgentPauseEntry) is kept byte for byte, one with a key or launcher
// filled in gets only those fields set, keeping any field this copy
// doesn't know (a newer copy's), and an entry this copy adds is written
// whole, at the end.
func patchAgentPauses(raws []json.RawMessage, more []AgentPause) (json.RawMessage, bool) {
	var theirs []AgentPause
	var at []int // where each of theirs is in raws
	for i, r := range raws {
		var p AgentPause
		if t := bytes.TrimSpace(r); len(t) == 0 || t[0] != '{' || json.Unmarshal(r, &p) != nil {
			continue
		}
		theirs, at = append(theirs, p), append(at, i)
	}
	out := unionAgentPauses(theirs, more)
	if slices.EqualFunc(out, theirs, sameAgentPauseEntry) {
		return nil, false
	}
	list := slices.Clone(raws)
	for j, p := range out {
		if j >= len(theirs) {
			b, err := json.Marshal(p)
			if err != nil {
				return nil, false
			}
			list = append(list, b)
			continue
		}
		if sameAgentPauseEntry(p, theirs[j]) {
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raws[at[j]], &obj) != nil || obj == nil {
			continue // read above as an object: kept as it is
		}
		for k, v := range map[string]string{"key": p.Key, "launcher": p.Launcher} {
			if v == "" {
				continue
			}
			b, err := json.Marshal(v)
			if err != nil {
				return nil, false
			}
			obj[k] = b
		}
		b, err := json.Marshal(obj)
		if err != nil {
			return nil, false
		}
		list[at[j]] = b
	}
	b, err := json.Marshal(list)
	if err != nil {
		return nil, false
	}
	return b, true
}

// Patch puts sf onto a saved row's JSON that this copy can't read as a
// whole, key by key, only ever the stricter way at now: a pause where the
// row has none or a less strict one (StricterPause: an ended pause counts
// as none, a shorter one is replaced), the agents paused here added to the
// row's paused agents, a stop that is on where the row has none or an ended one, the
// stricter mode, starts paused. A key of the row this copy can't read
// counts as the strictest and is kept, and every other key is kept as it
// is. changed is false when the row already holds it all.
func (sf Safety) Patch(raw []byte, now time.Time) (out []byte, changed bool, err error) {
	var row map[string]json.RawMessage
	if err := json.Unmarshal(raw, &row); err != nil {
		return nil, false, err
	}
	if row == nil {
		return nil, false, errors.New("settings row isn't a JSON object")
	}
	set := func(k string, v any) error {
		b, err := json.Marshal(v)
		if err == nil {
			row[k], changed = b, true
		}
		return err
	}
	unset := func(k string) bool {
		v, ok := row[k]
		return !ok || string(v) == "null"
	}
	if sf.Paused.On(now) {
		var theirs *Pause
		if unset("paused") || (json.Unmarshal(row["paused"], &theirs) == nil && StricterPause(sf.Paused, theirs, now) == sf.Paused) {
			if err := set("paused", sf.Paused); err != nil {
				return nil, false, err
			}
		}
	}
	if len(sf.PausedAgents) > 0 {
		var raws []json.RawMessage
		if unset("paused_agents") || json.Unmarshal(row["paused_agents"], &raws) == nil {
			// Compared by content, not length: a launcher (HoldLauncher)
			// or key (FillPauseKey) filled into an entry the row has
			// keeps the length but holds more, and must be written too
			// (#1554). The row's entries are patched as they are, so
			// fields a newer copy added to them are kept (#1585), and an
			// entry this copy can't read is kept as it is (#1619).
			if merged, ok := patchAgentPauses(raws, sf.PausedAgents); ok {
				row["paused_agents"], changed = merged, true
			}
		}
	}
	if sf.MergeStop.On() {
		var theirs *MergeStop
		if unset("merge_stop") || (json.Unmarshal(row["merge_stop"], &theirs) == nil && !theirs.On()) {
			if err := set("merge_stop", sf.MergeStop); err != nil {
				return nil, false, err
			}
		}
	}
	if sf.Mode != "" {
		var theirs string
		if unset("mode") || json.Unmarshal(row["mode"], &theirs) == nil {
			if m := StricterMode(sf.Mode, theirs); m != CleanMode(theirs) {
				if err := set("mode", m); err != nil {
					return nil, false, err
				}
			}
		}
	}
	if sf.StartsPaused {
		var theirs bool
		if unset("starts_paused") || (json.Unmarshal(row["starts_paused"], &theirs) == nil && !theirs) {
			if err := set("starts_paused", true); err != nil {
				return nil, false, err
			}
		}
	}
	if sf.OnlyKnownAgents {
		var theirs bool
		if unset("only_known_agents") || (json.Unmarshal(row["only_known_agents"], &theirs) == nil && !theirs) {
			if err := set("only_known_agents", true); err != nil {
				return nil, false, err
			}
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err = json.Marshal(row)
	return out, true, err
}
