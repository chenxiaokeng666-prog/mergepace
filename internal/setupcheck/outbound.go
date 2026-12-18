package setupcheck

import (
	"strings"

	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// KeyOutbound is the server Setup row (server admins) that shows what the
// server's file allows beyond public addresses: private addresses and a
// proxy for the addresses people type in (trust design, section 9).
const KeyOutbound = "outbound"

// OutboundRow is the server Setup row for o, the server's outbound rules
// (safehttp.ServerOutbound), and false when nothing is set: the default
// needs no row. Its note lists what gets looser, "Looser:" first, as every
// looser setting does; only the server's operator changes it, in the
// server's file, so the row offers no button.
func OutboundRow(o safehttp.Outbound) (Row, bool) {
	if o.Empty() {
		return Row{}, false
	}
	var looser []string
	title := "outbound.proxy.title"
	if allow := o.AllowList(); len(allow) > 0 {
		looser = append(looser, say("outbound.looser.allow", "{list}", strings.Join(allow, ", ")))
		title = "outbound.allow.title"
	}
	if p := o.Proxy(); p != "" {
		looser = append(looser, say("outbound.looser.proxy", "{proxy}", p))
	}
	return Row{Key: KeyOutbound, State: Optional, Title: say(title), Detail: say("outbound.detail"),
		NoteDetail: strings.Join(looser, " ")}, true
}
