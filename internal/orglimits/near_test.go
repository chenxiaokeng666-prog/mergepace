package orglimits

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

// #1542: the 80% line appears at 400 of 500 and not at 399.
func TestAtLeast80(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		used, limit int
		want        bool
	}{
		{400, 500, true}, {399, 500, false}, {500, 500, true}, {620, 500, true},
		{4, 5, true}, {3, 5, false}, {0, 1, false}, {1, 1, true}, {0, 0, false},
		{800, 1000, true}, {799, 1000, false},
	} {
		if got := AtLeast80(c.used, c.limit); got != c.want {
			t.Errorf("AtLeast80(%d, %d) = %v, want %v", c.used, c.limit, got, c.want)
		}
	}
}

func TestNearText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		n    Near
		want string
	}{
		{Near{"fabrikam", Repositories, 410, 500}, "fabrikam uses 410 of 500 repositories this server allows."},
		{Near{"fabrikam", Repositories, 620, 500}, "fabrikam has 620 repositories; this server allows 500, so no more can be added."},
		{Near{"fabrikam", Keys, 300, 300}, "fabrikam has 300 agent keys; this server allows 300, so no more can be added."},
		{Near{"fabrikam", Launchers, 40, 50}, "fabrikam uses 40 of 50 launchers this server allows."},
		{Near{"fabrikam", WaitingSlots, 850, 1000}, "fabrikam uses 850 of 1,000 waiting worker slots this server allows."},
		{Near{"fabrikam", Launchers, 1, 1}, "fabrikam has 1 launcher; this server allows 1, so no more can be added."},
	} {
		if got := c.n.Text(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.n, got, c.want)
		}
	}
}

// Every stored cap is checked against the organization's own cap; calls a
// minute never are.
func TestNearOf(t *testing.T) {
	t.Parallel()
	l := From(config.OrgLimits{Orgs: map[string]config.OrgCaps{"big": {Repositories: new(2000)}}})
	c := Counts{Repositories: 400, Keys: 240, Launchers: 39, WaitingSlots: 799, CallsPerMinute: 1500}
	got := NearOf(l, "fabrikam", c)
	if len(got) != 2 || got[0].Kind != Repositories || got[1].Kind != Keys {
		t.Errorf("fabrikam: %+v, want repositories and keys", got)
	}
	if got := NearOf(l, "Big", c); len(got) != 1 || got[0].Kind != Keys {
		t.Errorf("an organization's own cap counts: %+v", got)
	}
}

// The list is the organizations at 80% or more, worst first, at most max.
func TestNearOrgs(t *testing.T) {
	t.Parallel()
	counts := map[string]Counts{
		"calm":  {Repositories: 10},
		"half":  {Repositories: 399},
		"full":  {Launchers: 60},
		"close": {Repositories: 450, Keys: 290},
		"edge":  {Repositories: 400},
	}
	got := NearOrgs(Default(), counts, 20)
	var order []string
	for _, n := range got {
		order = append(order, n[0].Org)
	}
	if want := "full close edge"; strings.Join(order, " ") != want {
		t.Errorf("order %v, want %s", order, want)
	}
	if len(got[1]) != 2 {
		t.Errorf("close lists both its caps: %+v", got[1])
	}

	many := map[string]Counts{}
	for i := range 30 {
		many[fmt.Sprintf("o%02d", i)] = Counts{Repositories: 400 + i}
	}
	got = NearOrgs(Default(), many, 20)
	if len(got) != 20 || got[0][0].Org != "o29" || got[19][0].Org != "o10" {
		t.Errorf("at most 20, worst first: %d rows, first %+v, last %+v", len(got), got[0], got[len(got)-1])
	}
}
