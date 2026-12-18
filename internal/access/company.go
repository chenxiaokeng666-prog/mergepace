package access

import (
	"context"
	"slices"
	"time"
)

// Company sign-in (docs/design/access, "1. Who are you?" and "Sessions"):
// what a session's sign-ins through an organization's own provider, or a
// server-level method, let its grants do. The rules, each failing closed:
//   - an organization's provider vouches only for that organization: a
//     grant at an organization or below counts only with a code host
//     sign-in in this session or a sign-in through that organization's own
//     provider;
//   - a group grant counts only from the organization's own provider (the
//     provider config, tenant and group it names, from a sign-in in this
//     session through that organization), for a write only while that
//     sign-in is under GroupWriteAge old, and never for a sign-in made
//     before the person's stop at the grant's level (a Stops source);
//   - an organization that requires its sign-in (a Requires source) counts
//     a role from a grant there only with a sign-in through its provider in
//     this session; code host roles are unchanged;
//   - a code host role counts only with a code host sign-in in this
//     session (Session.CodeHost), so CodeHostOnly actions always need it.

// GroupWriteAge is how old a sign-in through an organization's provider may
// be for a write that relies on a group grant from it: under 1 hour
// ("Sign in again with your company to make this change").
const GroupWriteAge = time.Hour

// MaxSignIns is the most sign-ins of one session the check looks at, and
// MaxGroups the most groups of one sign-in (the design keeps at most 50:
// those that appear in some grant of that provider). Any beyond count
// for nothing.
const (
	MaxSignIns = 20
	MaxGroups  = 50
)

// SignIn is one sign-in in the session (the design's session_signins row):
// through an organization's own provider, or a server-level method.
type SignIn struct {
	// Provider is the provider config's ID.
	Provider string
	// Org is the organization the provider belongs to, as a plain level
	// (Org(id, name)); the zero Level for a server-level method, whose
	// sign-ins never vouch for an organization and whose groups never
	// match a grant.
	Org Level
	// Tenant is the provider's verified tenant or issuer for this sign-in.
	Tenant string
	// At is when the person signed in. The zero time counts as too old
	// for anything that asks how old a sign-in is.
	At time.Time
	// Groups is the stable group IDs this sign-in carried.
	Groups []string
}

// through is whether s is a sign-in through organization org's own
// provider.
func (s SignIn) through(org Level) bool {
	return s.Provider != "" && s.Org.Kind == Organization && s.Org.knownPlain() && same(s.Org, org)
}

// Session is a web session's sign-ins (the design's session_signins).
type Session struct {
	// SignIns is the session's sign-ins other than the code host's:
	// through an organization's own provider or a server-level method.
	SignIns []SignIn
	// CodeHost is whether the session also signed in through the code
	// host in this same session. Without it, no code host role counts (a
	// linked code host identity isn't enough), so no CodeHostOnly action
	// is allowed, and grants count only where a sign-in in the session
	// vouches for them.
	CodeHost bool
}

// signIns is who's sign-ins the check looks at: at most MaxSignIns.
func (w Who) signIns() []SignIn {
	if w.Session == nil {
		return nil
	}
	if len(w.Session.SignIns) > MaxSignIns {
		return w.Session.SignIns[:MaxSignIns]
	}
	return w.Session.SignIns
}

// codeHostSignedIn is whether this session signed in through the code host:
// one with no Session is (today's sessions, agent keys and connector
// sessions, which only ever carry the code host identity); one with a
// Session only when it says so.
func (w Who) codeHostSignedIn() bool { return w.Session == nil || w.Session.CodeHost }

// signedInThrough is whether this session has a sign-in through org's own
// provider.
func (w Who) signedInThrough(org Level) bool {
	for _, s := range w.signIns() {
		if s.through(org) {
			return true
		}
	}
	return false
}

// Stop is when a person's grants were stopped at a level ("Stop Ana's
// grants at fabrikam"): group grants there count only for sign-ins after At.
type Stop struct {
	Level Level
	At    time.Time
}

// Stops gives a person's stops (the design's grant_stops, through an
// adapter): the newest stop per level for who's account on levels (each
// plain), none for a level where they weren't stopped. When it can't
// answer, it returns an error, and no group grant counts.
type Stops interface {
	Stopped(ctx context.Context, who Who, levels []Level) ([]Stop, error)
}

// Requires says whether an organization requires its own sign-in
// ("Members of fabrikam sign in with …"). An error counts as required.
type Requires interface {
	Required(ctx context.Context, org Level) (bool, error)
}

// SignInNeeded is the sign-in that would let a refused action through, on
// Why.SignIn. Its zero value is none.
type SignInNeeded struct {
	// Org, when set, is the organization whose own provider the session
	// needs a sign-in through: a grant there didn't count without one.
	Org Level
	// Again is whether that sign-in is in the session but too old for a
	// write or made before a stop: a new one is needed.
	Again bool
	// CodeHost is whether the session needs a sign-in through the code
	// host: it has none, and the action needs a code host role, or no
	// grant was enough.
	CodeHost bool
}

// SignInWords is the missing sign-in in plain words, or "" when none is
// missing: "Sign in with your company (fabrikam) to do this." codeHost is the
// code host's name people see (its adapter's), for when a code host
// sign-in is what's missing.
func (w Why) SignInWords(codeHost string) string {
	n := w.SignIn
	switch {
	case n.Org.Kind == Organization && n.Org.Name != "" && n.Again:
		return "Sign in again with your company (" + n.Org.Name + ") to do this."
	case n.Org.Kind == Organization && n.Org.Name != "":
		return "Sign in with your company (" + n.Org.Name + ") to do this."
	case n.CodeHost && codeHost != "":
		return "Sign in with " + codeHost + " to do this."
	case n.CodeHost:
		return "Sign in with your code host account to do this."
	}
	return ""
}

// isGroup is whether g is a grant to a group of an organization's provider.
func (g Grant) isGroup() bool { return g.Group != "" }

// wellFormed is whether g names its grantee fully: a group grant its
// provider config, tenant and group; an account grant none of them.
func (g Grant) wellFormed() bool {
	if g.isGroup() {
		return g.Provider != "" && g.Tenant != ""
	}
	return g.Provider == "" && g.Tenant == ""
}

// matches is whether sign-in s, through organization org's own provider,
// carries group grant g: the same provider config, tenant and group.
func (g Grant) matches(s SignIn, org Level) bool {
	if !s.through(org) || s.Provider != g.Provider || s.Tenant != g.Tenant {
		return false
	}
	groups := s.Groups
	if len(groups) > MaxGroups {
		groups = groups[:MaxGroups]
	}
	return slices.Contains(groups, g.Group)
}

// now is the checker's clock.
func (c Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// counted is what granted found: the highest granted role that counts, and,
// when a higher one didn't count for want of a sign-in, that role and the
// sign-in it needs.
type counted struct {
	role    Role
	missed  Role
	signIn  SignInNeeded
	sources error
}

// miss notes that a grant of role didn't count without the sign-in n.
func (r *counted) miss(role Role, n SignInNeeded) {
	if role > r.missed {
		r.missed, r.signIn = role, n
	}
}

// company counts grants, the ones the source gave for the levels asked
// (all in organization org), under the company sign-in rules above.
// fresh is a write: group grants need a sign-in under GroupWriteAge.
// Stops and Requires are asked only when a grant depends on them; when one
// can't answer, the grants that depend on it don't count and its error
// comes back in sources.
func (c Checker) company(ctx context.Context, who Who, org Level, asked []Level, grants []Grant, fresh bool) counted {
	var out counted
	through := who.signedInThrough(org)
	vouched := who.codeHostSignedIn() || through
	account := None
	var groups []Grant
	for _, g := range grants {
		switch {
		case g.Role <= None || g.Role > Owner || !g.wellFormed() || !slices.ContainsFunc(asked, func(a Level) bool { return same(g.Level, a) }):
		case g.isGroup():
			groups = append(groups, g)
		case !vouched:
			out.miss(g.Role, SignInNeeded{Org: org})
		default:
			account = max(account, g.Role)
		}
	}

	// "Require this sign-in": an account grant counts only with a sign-in
	// through the organization's provider when it requires one (unknown
	// counts as required). Group grants have that sign-in already.
	if account > None && !through && c.Requires != nil {
		required, err := c.Requires.Required(ctx, org)
		if err != nil {
			out.sources = err
		}
		if required || err != nil {
			out.miss(account, SignInNeeded{Org: org})
			account = None
		}
	}
	out.role = account

	group := c.groups(ctx, who, org, asked, groups, fresh, &out)
	out.role = max(out.role, group)
	return out
}

// groups is the highest role of the group grants that count, noting those
// that need a new sign-in on out.
func (c Checker) groups(ctx context.Context, who Who, org Level, asked []Level, grants []Grant, fresh bool, out *counted) Role {
	var carried []Grant
	for _, g := range grants {
		if slices.ContainsFunc(who.signIns(), func(s SignIn) bool { return g.matches(s, org) }) {
			carried = append(carried, g)
		}
	}
	if len(carried) == 0 {
		return None
	}
	if c.Stops == nil {
		out.sources = ErrNoSource
		return None
	}
	stops, err := c.Stops.Stopped(ctx, who, asked)
	if err != nil {
		out.sources = err
		return None
	}
	now := c.now()
	best := None
	for _, g := range carried {
		var stopped time.Time
		for _, st := range stops {
			if same(st.Level, g.Level) && st.At.After(stopped) {
				stopped = st.At
			}
		}
		ok := false
		for _, s := range who.signIns() {
			if !g.matches(s, org) || s.At.IsZero() || !s.At.After(stopped) {
				continue
			}
			if fresh && now.Sub(s.At) >= GroupWriteAge {
				continue
			}
			ok = true
			break
		}
		if ok {
			best = max(best, g.Role)
		} else {
			out.miss(g.Role, SignInNeeded{Org: org, Again: true})
		}
	}
	return best
}
