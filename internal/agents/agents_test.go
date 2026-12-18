package agents

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 1, 1, 12, 0, 0, time.UTC)

// realStart knows only the start s-243914a716.
func realStart(id string) bool { return id == "s-243914a716" }

// A call's sighting is recorded by stable name, with how it came in. A name
// ending in a start ID is "started by Mergepace" only when that start is
// real (#1399): any agent may pick such a name.
func TestSightingAgent(t *testing.T) {
	for _, c := range []struct {
		s         Sighting
		name, via string
	}{
		{Sighting{Name: "Octo/Builder-C", Login: "octo", Connector: true}, "octo/builder-c", ViaConnector},
		{Sighting{Name: "builder-c"}, "builder-c", ViaKey},
		{Sighting{Name: "octo/builder-strong-s-243914a716", Login: "octo", Connector: true, StartKnown: realStart}, "octo/builder-strong", ViaStart},
		{Sighting{Name: "octo/builder-strong-s-0000000bad", Login: "octo", Connector: true, StartKnown: realStart}, "octo/builder-strong", ViaConnector},
		{Sighting{Name: "builder-strong-s-0000000bad", StartKnown: realStart}, "builder-strong", ViaKey},
		{Sighting{Name: "builder-strong-s-243914a716"}, "builder-strong", ViaKey},
	} {
		a := c.s.Agent(t0)
		if a.Name != c.name || a.Via != c.via || !a.FirstSeen.Equal(t0) || !a.LastSeen.Equal(t0) || a.Login != c.s.Login {
			t.Errorf("%+v: got %+v", c.s, a)
		}
	}
}

// The first call adds the name; later ones move its last call and keep
// the first.
func TestMemoryFirstSight(t *testing.T) {
	ctx := context.Background()
	var m Memory
	b := Book{Store: &m}
	first, err := b.Note(ctx, "Acme/App", Sighting{Name: "builder-c", Login: "octo", Connector: true}, t0)
	if err != nil || !first {
		t.Fatalf("first call: %v %v", first, err)
	}
	if first, _ := b.Note(ctx, "acme/app", Sighting{Name: "builder-c-s-7f3c", Login: "octo", Connector: true, StartKnown: func(id string) bool { return id == "s-7f3c" }}, t0.Add(2*time.Hour)); first {
		t.Fatal("a run of the same agent counted as new")
	}
	a, ok, _ := m.AgentSeen(ctx, "ACME/app", "builder-c")
	if !ok || !a.FirstSeen.Equal(t0) || !a.LastSeen.Equal(t0.Add(2*time.Hour)) || a.Via != ViaStart {
		t.Fatalf("got %+v %v", a, ok)
	}
	if !a.New(t0.Add(23*time.Hour)) || a.New(t0.Add(24*time.Hour)) {
		t.Error("new for 24 hours after the first call")
	}
	if a.Accepted() {
		t.Error("accepted without anyone accepting it")
	}
}

// A Book writes the same news at most once a minute.
func TestBookWritesOnceAMinute(t *testing.T) {
	ctx := context.Background()
	c := &counting{}
	b := Book{Store: c}
	for i := range 5 {
		b.Note(ctx, "acme/app", Sighting{Name: "b1"}, t0.Add(time.Duration(i)*time.Second))
	}
	if c.n != 1 {
		t.Fatalf("%d writes in 5 seconds, want 1", c.n)
	}
	b.Note(ctx, "acme/app", Sighting{Name: "b1"}, t0.Add(NoteEvery))
	b.Note(ctx, "acme/app", Sighting{Name: "b1", Connector: true}, t0.Add(NoteEvery))
	if c.n != 3 {
		t.Fatalf("%d writes, want 3 (a minute later, and a new way in)", c.n)
	}
	c.err = errors.New("down")
	b.Note(ctx, "acme/app", Sighting{Name: "b2"}, t0)
	c.err = nil
	b.Note(ctx, "acme/app", Sighting{Name: "b2"}, t0.Add(time.Second))
	if c.n != 5 {
		t.Fatalf("%d writes, want a failed write tried again", c.n)
	}
	if _, err := (&Book{Store: c}).Note(ctx, "acme/app", Sighting{Name: string(make([]byte, MaxName+1))}, t0); err != nil || c.n != 5 {
		t.Fatal("a name too long was written")
	}
}

type counting struct {
	Memory
	n   int
	err error
}

func (c *counting) NoteAgent(ctx context.Context, repo string, a Agent) (bool, error) {
	c.n++
	if c.err != nil {
		return false, c.err
	}
	return c.Memory.NoteAgent(ctx, repo, a)
}

// Only the MaxPerRepo names seen most lately are kept.
func TestMemoryBounded(t *testing.T) {
	ctx := context.Background()
	var m Memory
	for i := range MaxPerRepo + 5 {
		m.NoteAgent(ctx, "acme/app", Sighting{Name: fmt.Sprintf("b%03d", i)}.Agent(t0.Add(time.Duration(i)*time.Minute)))
	}
	list, _ := m.AgentsSeen(ctx, "acme/app")
	if len(list) != MaxPerRepo {
		t.Fatalf("%d kept, want %d", len(list), MaxPerRepo)
	}
	if list[0].Name != fmt.Sprintf("b%03d", MaxPerRepo+4) {
		t.Errorf("newest first: %s", list[0].Name)
	}
	if _, ok, _ := m.AgentSeen(ctx, "acme/app", "b004"); ok {
		t.Error("the oldest names were kept")
	}
	if _, ok, _ := m.AgentSeen(ctx, "acme/app", "b005"); !ok {
		t.Error("a name among the newest was dropped")
	}
}

// Past MaxPerRepo, names not accepted go before accepted ones, so a burst
// of new names doesn't undo acceptances; the new name always stays.
func TestMemoryBoundedKeepsAccepted(t *testing.T) {
	ctx := context.Background()
	var m Memory
	m.NoteAgent(ctx, "acme/app", Sighting{Name: "old"}.Agent(t0))
	m.AcceptAgents(ctx, "acme/app", "old", "admin", t0)
	for i := range MaxPerRepo + 5 {
		m.NoteAgent(ctx, "acme/app", Sighting{Name: fmt.Sprintf("j%03d", i)}.Agent(t0.Add(time.Duration(i+1)*time.Minute)))
	}
	if a, ok, _ := m.AgentSeen(ctx, "acme/app", "old"); !ok || !a.Accepted() {
		t.Fatal("an accepted agent was dropped while names not accepted were kept")
	}
	if _, ok, _ := m.AgentSeen(ctx, "acme/app", fmt.Sprintf("j%03d", MaxPerRepo+4)); !ok {
		t.Fatal("the new name was dropped")
	}
	if _, ok, _ := m.AgentSeen(ctx, "acme/app", "j005"); ok {
		t.Error("the oldest name not accepted was kept")
	}
	// Every name accepted: the accepted one seen longest ago goes.
	m.AcceptAgents(ctx, "acme/app", "", "admin", t0)
	m.NoteAgent(ctx, "acme/app", Sighting{Name: "new"}.Agent(t0.Add(time.Hour*24)))
	if _, ok, _ := m.AgentSeen(ctx, "acme/app", "old"); ok {
		t.Error("all accepted: the one seen longest ago was kept")
	}
	if list, _ := m.AgentsSeen(ctx, "acme/app"); len(list) != MaxPerRepo {
		t.Errorf("%d kept", len(list))
	}
}

// Accepting one agent, then all, marks each once.
func TestMemoryAccept(t *testing.T) {
	ctx := context.Background()
	var m Memory
	for _, n := range []string{"a", "b", "c"} {
		m.NoteAgent(ctx, "acme/app", Sighting{Name: n}.Agent(t0))
	}
	if n, _ := m.AcceptAgents(ctx, "acme/app", "b", "admin", t0); n != 1 {
		t.Fatalf("accepted %d", n)
	}
	if n, _ := m.AcceptAgents(ctx, "acme/app", "b", "other", t0.Add(time.Hour)); n != 0 {
		t.Fatal("accepted twice")
	}
	if n, _ := m.AcceptAgents(ctx, "acme/app", "", "admin", t0.Add(time.Hour)); n != 2 {
		t.Fatalf("accepted %d of the rest", n)
	}
	b, _, _ := m.AgentSeen(ctx, "acme/app", "b")
	if b.AcceptedBy != "admin" || !b.AcceptedAt.Equal(t0) {
		t.Errorf("first acceptance changed: %+v", b)
	}
	if n, _ := m.AcceptAgents(ctx, "other/repo", "", "admin", t0); n != 0 {
		t.Error("accepted in another repository")
	}
}

// #275: a call with a key records its ID; a newer call without one keeps
// it, a newer call with another key replaces it, an older call changes
// nothing; a Book writes again when the key changes.
func TestMemoryKeyID(t *testing.T) {
	ctx := context.Background()
	var m Memory
	b := Book{Store: &m}
	b.Note(ctx, "acme/app", Sighting{Name: "b1", KeyID: "k1"}, t0)
	b.Note(ctx, "acme/app", Sighting{Name: "b1", Connector: true}, t0.Add(time.Hour))
	if a, _, _ := m.AgentSeen(ctx, "acme/app", "b1"); a.KeyID != "k1" || a.Via != ViaConnector {
		t.Fatalf("a call without a key: %+v", a)
	}
	b.Note(ctx, "acme/app", Sighting{Name: "b1", KeyID: "k2"}, t0.Add(time.Hour+time.Second))
	if a, _, _ := m.AgentSeen(ctx, "acme/app", "b1"); a.KeyID != "k2" {
		t.Fatalf("a call with another key within a minute: %+v", a)
	}
	m.NoteAgent(ctx, "acme/app", Sighting{Name: "b1", KeyID: "k0"}.Agent(t0))
	if a, _, _ := m.AgentSeen(ctx, "acme/app", "b1"); a.KeyID != "k2" {
		t.Fatalf("an older call: %+v", a)
	}
}

// A Book looks a start up only when it writes the call, not on each call
// it skips (#1399).
func TestBookLooksUpStartOnWrite(t *testing.T) {
	ctx := context.Background()
	var m Memory
	b := Book{Store: &m}
	asked := 0
	s := Sighting{Name: "b-s-243914a716", StartKnown: func(id string) bool { asked++; return realStart(id) }}
	for i := range 5 {
		if _, err := b.Note(ctx, "acme/app", s, t0.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if asked != 1 {
		t.Fatalf("start looked up %d times, want 1", asked)
	}
	if a, _, _ := m.AgentSeen(ctx, "acme/app", "b"); a.Via != ViaStart {
		t.Fatalf("via %q", a.Via)
	}
}

// listCounting counts AgentsSeen reads.
type listCounting struct {
	Memory
	reads int
	err   error
}

func (c *listCounting) AgentsSeen(ctx context.Context, repo string) ([]Agent, error) {
	c.reads++
	if c.err != nil {
		return nil, c.err
	}
	return c.Memory.AgentsSeen(ctx, repo)
}

// Listed reads each repository's list at most once per ListFor, whoever
// asks; a new agent noted here, or Forget, shows at once (#1399).
func TestBookListed(t *testing.T) {
	ctx := context.Background()
	c := &listCounting{}
	b := Book{Store: c}
	now := t0
	clock := func() time.Time { return now }
	b.Note(ctx, "acme/app", Sighting{Name: "b1"}, now)
	for range 5 {
		list, err := b.Listed(ctx, "Acme/App", clock)
		if err != nil || len(list) != 1 || list[0].Name != "b1" {
			t.Fatalf("listed %+v %v", list, err)
		}
	}
	if c.reads != 1 {
		t.Fatalf("%d reads, want 1", c.reads)
	}
	// Accepted elsewhere: the list still shows the old one until it ends.
	c.AcceptAgents(ctx, "acme/app", "", "octo", now)
	if list, _ := b.Listed(ctx, "acme/app", clock); list[0].Accepted() {
		t.Fatal("read again before ListFor")
	}
	b.Forget("ACME/app")
	if list, _ := b.Listed(ctx, "acme/app", clock); !list[0].Accepted() || c.reads != 2 {
		t.Fatalf("after Forget: %+v, %d reads", list, c.reads)
	}
	// A new agent noted through the Book shows at once.
	b.Note(ctx, "acme/app", Sighting{Name: "b2"}, now)
	if list, _ := b.Listed(ctx, "acme/app", clock); len(list) != 2 {
		t.Fatalf("new agent not shown: %+v", list)
	}
	now = now.Add(ListFor)
	b.Listed(ctx, "acme/app", clock)
	if c.reads != 4 {
		t.Fatalf("%d reads after ListFor, want 4", c.reads)
	}
	// A failed read is an error, not an empty list.
	b.Forget("acme/app")
	c.err = errors.New("down")
	if _, err := b.Listed(ctx, "acme/app", clock); err == nil {
		t.Fatal("no error from a failed read")
	}
}

// Listed keeps at most maxLists repositories, dropping the one used
// longest ago.
func TestBookListedBounded(t *testing.T) {
	ctx := context.Background()
	b := Book{Store: &Memory{}}
	clock := func() time.Time { return t0 }
	for i := range maxLists + 3 {
		b.Listed(ctx, fmt.Sprintf("acme/r%d", i), clock)
	}
	if n := len(b.lists.byRepo); n != maxLists || b.lists.order.Len() != maxLists {
		t.Fatalf("%d lists kept, want %d", n, maxLists)
	}
	if _, ok := b.lists.byRepo["acme/r0"]; ok {
		t.Fatal("the one used longest ago was kept")
	}
}

// #2966: forgetting one name changes only that name in that repository; a
// Book then writes its next call at once, as new.
func TestForgetAgent(t *testing.T) {
	ctx := context.Background()
	b := &Book{Store: &Memory{}}
	for _, repo := range []string{"acme/app", "other/repo"} {
		for _, n := range []string{"a", "b"} {
			if _, err := b.Note(ctx, repo, Sighting{Name: n}, t0); err != nil {
				t.Fatal(err)
			}
		}
	}
	if found, err := b.ForgetAgent(ctx, "ACME/app", "a"); err != nil || !found {
		t.Fatalf("forget: %v %v", found, err)
	}
	if found, _ := b.ForgetAgent(ctx, "acme/app", "a"); found {
		t.Error("forgot a name twice")
	}
	if _, ok, _ := b.Store.AgentSeen(ctx, "acme/app", "a"); ok {
		t.Error("still kept")
	}
	for _, kept := range [][2]string{{"acme/app", "b"}, {"other/repo", "a"}} {
		if _, ok, _ := b.Store.AgentSeen(ctx, kept[0], kept[1]); !ok {
			t.Errorf("%v was forgotten too", kept)
		}
	}
	first, err := b.Note(ctx, "acme/app", Sighting{Name: "a"}, t0.Add(time.Second))
	if err != nil || !first {
		t.Fatalf("calling in again: first %v, %v", first, err)
	}
}
