package web

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
)

// mostAgentsHeld makes app's dispatcher say "Most agents at once" has held
// a free task since since.
func mostAgentsHeld(app *Server, since time.Time) {
	app.live.WG.Wait() // a page's background read still uses Held
	app.Launch.Held = func(string) []dispatch.HeldReason {
		return []dispatch.HeldReason{{Why: "acme/app has as many agents working or starting as “Most agents at once” allows (3): the free task waits for one of them to finish.",
			Since: since, Code: dispatch.HeldMostAgents, Role: dispatch.RoleBuilder}}
	}
}

// primaryButtons counts the filled buttons in body: a button or a link
// whose class has "primary".
func primaryButtons(body string) int {
	n := 0
	for _, tag := range regexp.MustCompile(`<(?:button|a)\b[^>]*>`).FindAllString(body, -1) {
		if m := regexp.MustCompile(`class="([^"]*)"`).FindStringSubmatch(tag); m != nil && slices.Contains(strings.Fields(m[1]), "primary") {
			n++
		}
	}
	return n
}

type lowLimit struct{ until time.Time }

func (l lowLimit) Error() string              { return "limit" }
func (l lowLimit) LimitedUntil() time.Time    { return l.until }
func (l lowLimit) LimitText(time.Time) string { return "limit" }
