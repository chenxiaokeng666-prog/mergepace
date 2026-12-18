package agentrules

import (
	"strings"
	"testing"
)

// Under a locked level, a save may remove or keep blocks (in any order);
// adding one or changing one is refused with the design's words.
func TestBelowLock(t *testing.T) {
	t.Parallel()
	a := Block{Title: "A", Text: "a"}
	b := Block{Title: "B", Text: "b", Roles: []string{RoleBuilder}}
	p := reviewerP("P", Warn)
	p.ID = "p1"
	was := []Block{a, b, p}
	pNoID := p
	pNoID.ID = ""
	for name, now := range map[string][]Block{
		"unchanged":         was,
		"one removed":       {a, p},
		"all removed":       nil,
		"reordered":         {p, b, a},
		"principle id gone": {a, b, pNoID},
	} {
		if err := BelowLock("fabrikam", was, now); err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	const edit = "fabrikam locked rules: you can remove this block, not change it."
	stricter := p
	stricter.WhenFails = BlockMerge
	for name, c := range map[string]struct {
		now  []Block
		want string
	}{
		"text edited":        {[]Block{a, {Title: "B", Text: "b, edited", Roles: b.Roles}, p}, edit + ` Rule 2 ("B") was changed`},
		"title edited":       {[]Block{{Title: "A2", Text: "a"}, b, p}, edit + ` Rule 1 ("A2") was changed`},
		"roles dropped":      {[]Block{a, {Title: "B", Text: "b"}, p}, edit},
		"principle edited":   {[]Block{a, b, stricter}, edit},
		"edited and removed": {[]Block{{Title: "A", Text: "a!"}}, edit},
		"added":              {[]Block{a, b, p, {Title: "C", Text: "c"}}, `fabrikam locked rules: you can't add a rule here. Remove Rule 4 ("C"), or ask an admin of fabrikam to unlock rules.`},
		"added to none":      {[]Block{{Title: "C", Text: "c"}}, "you can't add a rule here"},
		"kept twice":         {[]Block{a, a, b, p}, "you can't add a rule here"},
	} {
		was := was
		if name == "added to none" {
			was = nil
		}
		err := BelowLock("fabrikam", was, c.now)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// Blocks set below a locked level before the lock keep being sent, marked
// with the highest level that locks; the locking level's own blocks and
// those above it aren't marked. A lock Mergepace doesn't know locks.
func TestStackKeepsBlocksBelowALock(t *testing.T) {
	t.Parallel()
	org := Organization("fabrikam", []Block{{Title: "O", Text: "o"}})
	org.Lock = Locked
	proj := Project("Mobile app", []Block{{Title: "P", Text: "p"}})
	proj.Lock = Locked
	repo := Repository("fabrikam/app", []Block{{Title: "R", Text: "r"}})
	got := Stack(Server([]Block{{Title: "S", Text: "s"}}), org, proj, repo)
	marks := map[string]string{}
	for _, r := range got {
		marks[r.Title] = r.From.BeforeLockText()
	}
	want := map[string]string{"S": "", "O": "", "P": "Added before fabrikam locked rules", "R": "Added before fabrikam locked rules"}
	if len(got) != 4 || len(marks) != 4 {
		t.Fatalf("blocks dropped: %+v", got)
	}
	for title, w := range want {
		if marks[title] != w {
			t.Errorf("%s: mark %q, want %q", title, marks[title], w)
		}
	}

	server := Server([]Block{{Title: "S", Text: "s"}})
	server.Lock = "frozen" // not a kind Mergepace knows
	got = Stack(server, Organization("fabrikam", nil), Repository("fabrikam/app", []Block{{Title: "R", Text: "r"}}))
	if got[1].From.BeforeLockText() != "Added before this Mergepace server locked rules" {
		t.Fatalf("an unknown lock didn't lock: %+v", got[1].From)
	}
	open := Organization("fabrikam", nil)
	open.Lock = Open
	if got := Stack(open, Repository("fabrikam/app", []Block{{Title: "R", Text: "r"}})); got[0].From.AddedBeforeLock != "" {
		t.Fatalf("an open level marked blocks below: %+v", got[0].From)
	}
	if Lock("").Locks() || Open.Locks() || !Locked.Locks() {
		t.Fatal("lock kinds")
	}
}
