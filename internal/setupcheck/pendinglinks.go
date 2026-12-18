package setupcheck

import (
	"strconv"
	"strings"
)

// KeyPendingLinks is the server Setup row (server admins) for the code
// accounts the server's file links to an organization that the code host
// hasn't confirmed yet (#5630): Mergepace links each one as soon as the
// app is installed there. Shown only while there is one; it reads only
// what Mergepace saved (store.DB.PendingLinks), nothing on the code host.
const KeyPendingLinks = "pending_links"

// ProblemPendingLink is the row's one case.
const ProblemPendingLink = "pending_link"

// maxPendingNamed bounds the links one row names; the rest are counted.
const maxPendingNamed = 5

// PendingLink is one code account the server's file names (its login on
// the code host) and the organization it names it for.
type PendingLink struct {
	Account, Org string
}

// PendingLinksRow is the row for list, the server file's links waiting
// for host (the code host's name) to confirm them, more saying there are
// others not in list; false when there are none. Its one next action is
// installing the app on each account.
func PendingLinksRow(host string, list []PendingLink, more bool) (Row, bool) {
	if len(list) == 0 {
		return Row{}, false
	}
	v := []string{"{host}", host}
	if len(list) == 1 && !more {
		v = append(v, "{account}", list[0].Account, "{org}", list[0].Org)
		return Row{Key: KeyPendingLinks, State: Problem, Problem: ProblemPendingLink,
			Title: say("pending_link.title.one", v...), Detail: say("pending_link.detail.one", v...)}, true
	}
	named := make([]string, 0, min(len(list), maxPendingNamed))
	for _, l := range list[:min(len(list), maxPendingNamed)] {
		named = append(named, say("pending_link.pair", "{account}", l.Account, "{org}", l.Org))
	}
	n := strconv.Itoa(len(list))
	if more {
		n += "+"
	}
	list2 := strings.Join(named, ", ")
	if rest := len(list) - len(named); rest > 0 || more {
		list2 += " " + say("pending_link.more")
	}
	v = append(v, "{n}", n, "{list}", list2)
	return Row{Key: KeyPendingLinks, State: Problem, Problem: ProblemPendingLink,
		Title: say("pending_link.title.many", v...), Detail: say("pending_link.detail.many", v...)}, true
}
