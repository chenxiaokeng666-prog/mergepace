package orglimits

import (
	"fmt"
	"slices"
	"strings"
)

// NearKinds are the caps an organization is warned about at 80% (launch
// design, "Seen before it bites"): the counts kept in the database. Calls
// a minute are left out: they are a rate counted in memory on each server
// copy, so a line about them would come and go between reloads (#1542).
var NearKinds = []Kind{Repositories, Keys, Launchers, WaitingSlots}

// Counts are what one organization holds of each cap's kind.
type Counts map[Kind]int

// Near is one cap an organization uses 80% or more of.
type Near struct {
	Org  string // as given
	Kind Kind
	Used int
	Cap  int
}

// AtLeast80 says whether used is 80% or more of limit: 400 of 500 is, 399
// isn't. Whole numbers only, so nothing is rounded up.
func AtLeast80(used, limit int) bool {
	return limit > 0 && int64(used)*5 >= int64(limit)*4
}

// NearOf is org's caps (NearKinds, in that order) at 80% or more under l.
func NearOf(l Limits, org string, c Counts) []Near {
	var out []Near
	for _, k := range NearKinds {
		limit := l.Cap(org, k)
		if n := c[k]; AtLeast80(n, limit) {
			out = append(out, Near{Org: org, Kind: k, Used: n, Cap: limit})
		}
	}
	return out
}

// worse says whether a uses more of its cap than b.
func worse(a, b Near) bool {
	return int64(a.Used)*int64(b.Cap) > int64(b.Used)*int64(a.Cap)
}

// Worst is the organization's cap it uses most of, of near (not empty).
func Worst(near []Near) Near {
	w := near[0]
	for _, n := range near[1:] {
		if worse(n, w) {
			w = n
		}
	}
	return w
}

// NearOrgs is the organizations in counts (by name) at 80% or more of any
// of their caps under l, each with its caps that are, worst organization
// first (the one using the largest share of a cap; ties by name), at most
// max of them.
func NearOrgs(l Limits, counts map[string]Counts, max int) [][]Near {
	var out [][]Near
	for org, c := range counts {
		if near := NearOf(l, org, c); len(near) > 0 {
			out = append(out, near)
		}
	}
	slices.SortFunc(out, func(a, b []Near) int {
		wa, wb := Worst(a), Worst(b)
		switch {
		case worse(wa, wb):
			return -1
		case worse(wb, wa):
			return 1
		}
		return strings.Compare(strings.ToLower(wa.Org), strings.ToLower(wb.Org))
	})
	if len(out) > max {
		out = out[:max]
	}
	return out
}

// nouns are each kind's words, one and many.
var nouns = map[Kind][2]string{
	Repositories: {"repository", "repositories"},
	Keys:         {"agent key", "agent keys"},
	Launchers:    {"launcher", "launchers"},
	WaitingSlots: {"waiting worker slot", "waiting worker slots"},
}

// noun is n of k in words ("1 repository", "1,000 waiting worker slots").
func noun(n int, k Kind) string {
	w, ok := nouns[k]
	if !ok {
		w = [2]string{strings.ReplaceAll(string(k), "_", " "), strings.ReplaceAll(string(k), "_", " ")}
	}
	if n == 1 {
		return "1 " + w[0]
	}
	return Thousands(n) + " " + w[1]
}

// Text is the line the design shows: "fabrikam uses 410 of 500 repositories
// this server allows." below the cap, and at or above it, where nothing
// more can be added, "fabrikam has 620 repositories; this server allows 500,
// so no more can be added." It names only n's organization.
func (n Near) Text() string {
	if n.Used >= n.Cap {
		return fmt.Sprintf("%s has %s; this server allows %s, so no more can be added.", n.Org, noun(n.Used, n.Kind), Thousands(n.Cap))
	}
	return fmt.Sprintf("%s uses %s of %s this server allows.", n.Org, Thousands(n.Used), noun(n.Cap, n.Kind))
}
