// Package agents keeps the agent names seen in each repository (#157): each
// stable name (agentname.Stable, so every run of one role is one agent),
// when it was first and last seen, the login behind it, how it connects
// (the connector, an access key, or a run Mergepace started), the ID of the
// access key its calls used (never the key itself, #275) and whether it was
// accepted. The repository page shows a new agent for a day after its
// first call, and with "Only known agents" on (settings.Settings
// .OnlyKnownAgents) an agent must be accepted once before it gets work.
//
// The list is bounded: MaxPerRepo names per repository. Names not accepted
// are dropped first, the one seen longest ago first, so a burst of new
// names never makes admins accept their agents again; accepted names go
// only when every kept name is accepted. A Store keeps it (Memory in one server copy,
// the database for every copy); a Book in front of it writes each name's
// news at most once every NoteEvery, so an agent's every call doesn't
// cost a write, and keeps each repository's list for the pages a few
// seconds (Listed), so every viewer's page doesn't cost a read.
package agents

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/agentname"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/listcache"
)

// How an agent connects (Agent.Via).
const (
	// ViaConnector: through the MCP connector, signed in with the code host.
	ViaConnector = "connector"
	// ViaKey: through the API, with an access key.
	ViaKey = "key"
	// ViaStart: a run Mergepace started (its name ends with the ID of a
	// start Mergepace made: Sighting.StartKnown).
	ViaStart = "start"
)

// MaxPerRepo is how many names each repository keeps.
const MaxPerRepo = 200

// MaxName is the longest name kept (longer ones aren't recorded).
const MaxName = 200

// NewFor is how long an agent counts as new after its first call.
const NewFor = 24 * time.Hour

// NoteEvery is how often a Book writes the same agent's news.
const NoteEvery = time.Minute

// Agent is one agent name seen in a repository.
type Agent struct {
	// Name is the stable name (agentname.Stable): lower case, no start ID.
	Name string `json:"name"`
	// Login is the code host login behind the latest call ("" when the call
	// had none, e.g. the server-wide access key).
	Login string `json:"login,omitempty"`
	// Via is how the latest call came in: ViaConnector, ViaKey or ViaStart.
	Via       string    `json:"via"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
	// KeyID is the ID (nonce) of the access key its latest call with a key
	// used: the key itself, or a start key's worker key ("" when no call
	// came with one). A call without a key (the connector, the server-wide
	// key, a CI job's start key) leaves it as it was. Never the key itself,
	// and never sent (no JSON).
	KeyID string `json:"-"`
	// AcceptedBy and AcceptedAt say who accepted it, and when (zero: not
	// accepted).
	AcceptedBy string    `json:"accepted_by,omitempty"`
	AcceptedAt time.Time `json:"accepted_at,omitzero"`
}

// Accepted reports whether a was accepted.
func (a Agent) Accepted() bool { return !a.AcceptedAt.IsZero() }

// New reports whether a's first call was less than NewFor before now.
func (a Agent) New(now time.Time) bool {
	return !a.FirstSeen.IsZero() && now.Sub(a.FirstSeen) < NewFor
}

// ViaText is how a connects, in words: "via the connector", "via an access
// key", "started by Mergepace".
func (a Agent) ViaText() string {
	switch a.Via {
	case ViaConnector:
		return "via the connector"
	case ViaKey:
		return "via an access key"
	case ViaStart:
		return "started by Mergepace"
	}
	return "via an unknown way"
}

// Sighting is what a call tells about its agent: the full name it used,
// the login behind it, whether it came through the connector, and the ID of
// the access key it used ("" for none).
type Sighting struct {
	Name      string
	Login     string
	Connector bool
	KeyID     string
	// StartKnown reports whether a start ID is one Mergepace made. A name
	// ending in a start ID counts as ViaStart only when it says yes: any
	// agent may pick such a name, and admins read "started by Mergepace"
	// to decide whether to accept it. nil: no start is known.
	StartKnown func(startID string) bool
}

// Agent is the record a call by s at now adds or updates.
func (s Sighting) Agent(now time.Time) Agent {
	a := s.agent(now)
	if _, id, ok := launcher.StartIDFromAgent(strings.TrimSpace(s.Name)); ok && s.StartKnown != nil && s.StartKnown(id) {
		a.Via = ViaStart
	}
	return a
}

// agent is Agent without looking up a start (ViaConnector or ViaKey).
func (s Sighting) agent(now time.Time) Agent {
	via := ViaKey
	if s.Connector {
		via = ViaConnector
	}
	now = now.UTC()
	return Agent{Name: agentname.Stable(s.Name), Login: s.Login, Via: via, KeyID: s.KeyID, FirstSeen: now, LastSeen: now}
}

// Store keeps the agents seen per repository. Repositories are compared in
// lower case and names are stable names.
type Store interface {
	// NoteAgent records a call by a.Name in repo at a.LastSeen: a new name
	// is added with a.FirstSeen, a known one gets the newer LastSeen and
	// the latest Login and Via, and the latest KeyID when a.KeyID isn't
	// "" (a call without a key keeps the one before). Past MaxPerRepo
	// names, the new name stays and others are dropped: first names not
	// accepted, then accepted ones, each the one seen longest ago first.
	// first reports whether the name was new.
	NoteAgent(ctx context.Context, repo string, a Agent) (first bool, err error)
	// AgentsSeen lists repo's agents, the one seen most lately first.
	AgentsSeen(ctx context.Context, repo string) ([]Agent, error)
	// AgentSeen is repo's agent name (a stable name); ok is false when it
	// isn't kept.
	AgentSeen(ctx context.Context, repo, name string) (a Agent, ok bool, err error)
	// AcceptAgents marks repo's agent name accepted by who at at, or every
	// agent kept for repo when name is "". Accepted ones stay as they were.
	// n is how many were accepted now.
	AcceptAgents(ctx context.Context, repo, name, who string, at time.Time) (n int, err error)
	// ForgetAgent removes repo's agent name (a stable name) from the agents
	// seen; found says it was kept. Nothing else changes (keys, claims and
	// history stay), and a later call by that name is added as new.
	ForgetAgent(ctx context.Context, repo, name string) (found bool, err error)
}

// Memory is a Store in this server copy's memory.
type Memory struct {
	mu     sync.Mutex
	byRepo map[string]map[string]Agent
}

var _ Store = (*Memory)(nil)

func repoKey(repo string) string { return strings.ToLower(strings.TrimSpace(repo)) }

// NoteAgent implements Store.
func (m *Memory) NoteAgent(_ context.Context, repo string, a Agent) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.byRepo == nil {
		m.byRepo = map[string]map[string]Agent{}
	}
	k := repoKey(repo)
	names := m.byRepo[k]
	if names == nil {
		names = map[string]Agent{}
		m.byRepo[k] = names
	}
	was, ok := names[a.Name]
	if ok {
		if a.LastSeen.After(was.LastSeen) {
			was.LastSeen, was.Login, was.Via = a.LastSeen, a.Login, a.Via
			if a.KeyID != "" {
				was.KeyID = a.KeyID
			}
		}
		names[a.Name] = was
		return false, nil
	}
	names[a.Name] = a
	for len(names) > MaxPerRepo {
		drop, found := "", false
		for n, x := range names {
			if n != a.Name && (!found || dropsBefore(n, x, drop, names[drop])) {
				drop, found = n, true
			}
		}
		delete(names, drop)
	}
	return true, nil
}

// dropsBefore reports whether name n (agent x) is dropped before name m
// (agent y) when a repository has too many: not accepted first, then the
// one seen longest ago, then by name.
func dropsBefore(n string, x Agent, m string, y Agent) bool {
	if x.Accepted() != y.Accepted() {
		return !x.Accepted()
	}
	if !x.LastSeen.Equal(y.LastSeen) {
		return x.LastSeen.Before(y.LastSeen)
	}
	return n > m
}

// AgentsSeen implements Store.
func (m *Memory) AgentsSeen(_ context.Context, repo string) ([]Agent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Agent, 0, len(m.byRepo[repoKey(repo)]))
	for _, a := range m.byRepo[repoKey(repo)] {
		out = append(out, a)
	}
	Sort(out)
	return out, nil
}

// AgentSeen implements Store.
func (m *Memory) AgentSeen(_ context.Context, repo, name string) (Agent, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.byRepo[repoKey(repo)][name]
	return a, ok, nil
}

// AcceptAgents implements Store.
func (m *Memory) AcceptAgents(_ context.Context, repo, name, who string, at time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, a := range m.byRepo[repoKey(repo)] {
		if (name == "" || k == name) && !a.Accepted() {
			a.AcceptedBy, a.AcceptedAt = who, at.UTC()
			m.byRepo[repoKey(repo)][k] = a
			n++
		}
	}
	return n, nil
}

// ForgetAgent implements Store.
func (m *Memory) ForgetAgent(_ context.Context, repo, name string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := m.byRepo[repoKey(repo)]
	_, ok := names[name]
	delete(names, name)
	return ok, nil
}

// Sort puts the agent seen most lately first (then by name).
func Sort(list []Agent) {
	sort.SliceStable(list, func(i, j int) bool {
		if !list[i].LastSeen.Equal(list[j].LastSeen) {
			return list[i].LastSeen.After(list[j].LastSeen)
		}
		return list[i].Name < list[j].Name
	})
}

// maxNoted bounds a Book's memory of recent writes. When full, it gives up
// the oldest mark of the organization with the most, never another's (#3508).
const maxNoted = 10000

// notedOwner is the group of a noted key: the repository's owner.
func notedOwner(k string) string {
	repo, _, _ := strings.Cut(k, "\x00")
	owner, _, _ := strings.Cut(repo, "/")
	return owner
}

// Book records sightings in a Store, writing the same agent's news (same
// repository, name, login, way in and key) at most once every NoteEvery.
type Book struct {
	Store Store

	mu    sync.Mutex
	noted *listcache.LRU[string, time.Time] // made on first use
	lists lists
}

// Note records s, a call in repo at now. A name too long, or an empty one,
// isn't recorded. A start is looked up (s.StartKnown) only when the call
// is written, not on every call.
func (b *Book) Note(ctx context.Context, repo string, s Sighting, now time.Time) (first bool, err error) {
	if b == nil || b.Store == nil {
		return false, nil
	}
	a := s.agent(now)
	if a.Name == "" || len(a.Name) > MaxName {
		return false, nil
	}
	_, _, shaped := launcher.StartIDFromAgent(strings.TrimSpace(s.Name))
	k := repoKey(repo) + "\x00" + a.Name + "\x00" + a.Login + "\x00" + a.Via + "\x00" + a.KeyID
	if shaped {
		k += "\x00start"
	}
	b.mu.Lock()
	if b.noted == nil {
		b.noted = listcache.NewLRU[string, time.Time](maxNoted, maxNoted, notedOwner)
	}
	if at, ok := b.noted.Get(k); ok && now.Sub(at) < NoteEvery && !now.Before(at) {
		b.mu.Unlock()
		return false, nil
	}
	b.noted.Put(k, now)
	b.mu.Unlock()
	first, err = b.Store.NoteAgent(ctx, repo, s.Agent(now))
	if err != nil {
		// Write it again on the next call.
		b.mu.Lock()
		b.noted.Delete(k)
		b.mu.Unlock()
	}
	if first {
		// A new agent shows on this copy's pages at once.
		b.Forget(repo)
	}
	return first, err
}

// ForgetAgent removes name (a stable name) from repo's agents seen, then
// makes this copy write its next call, whenever it comes, as a new agent
// (Note writes the same agent's news at most once every NoteEvery) and
// show the change on its pages at once. found says the name was kept.
func (b *Book) ForgetAgent(ctx context.Context, repo, name string) (found bool, err error) {
	if b == nil || b.Store == nil {
		return false, nil
	}
	found, err = b.Store.ForgetAgent(ctx, repo, name)
	prefix := repoKey(repo) + "\x00" + name + "\x00"
	b.mu.Lock()
	if b.noted != nil {
		b.noted.DeleteFunc(func(k string) bool { return strings.HasPrefix(k, prefix) })
	}
	b.mu.Unlock()
	b.Forget(repo)
	return found, err
}

// ListFor is how long Listed keeps a repository's list.
const ListFor = 10 * time.Second

// maxLists bounds how many repositories' lists a Book keeps for Listed;
// the one used longest ago is dropped first.
const maxLists = 1000

// ErrLoading is Listed's answer while the first read of a repository's
// list hasn't finished within the caller's time.
var ErrLoading = errors.New("the agents seen are still loading")

// lists keeps, per repository, the list Listed answers (listcache: one
// read at a time, shared by every caller). The zero value works.
type lists struct {
	mu     sync.Mutex
	byRepo map[string]*list.Element // of *listEntry
	order  list.List                // used last in front
}

type listEntry struct {
	key string
	lc  *listcache.Cache
}

// Forget drops repo's list kept for Listed, so the next read sees a change
// (a new agent, an accept).
func (b *Book) Forget(repo string) {
	if b == nil {
		return
	}
	c := &b.lists
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.byRepo[repoKey(repo)]; el != nil {
		c.order.Remove(el)
		delete(c.byRepo, repoKey(repo))
	}
}

// Listed is repo's agents (Store.AgentsSeen) for display, read at most
// once per ListFor by clock and shared by every caller: a page asking
// every few seconds per viewer costs one read. Holds and accepting must
// read the Store itself, never this list. While the first read runs past
// ctx it answers ErrLoading.
func (b *Book) Listed(ctx context.Context, repo string, clock func() time.Time) ([]Agent, error) {
	if b == nil || b.Store == nil {
		return nil, nil
	}
	c, key := &b.lists, repoKey(repo)
	c.mu.Lock()
	el := c.byRepo[key]
	if el == nil {
		if c.byRepo == nil {
			c.byRepo = map[string]*list.Element{}
		}
		for len(c.byRepo) >= maxLists {
			back := c.order.Back()
			c.order.Remove(back)
			delete(c.byRepo, back.Value.(*listEntry).key)
		}
		el = c.order.PushFront(&listEntry{key: key, lc: &listcache.Cache{TTL: ListFor, FailTTL: ListFor, Timeout: 5 * time.Second, Now: clock}})
		c.byRepo[key] = el
	} else {
		c.order.MoveToFront(el)
	}
	lc := el.Value.(*listEntry).lc
	c.mu.Unlock()
	lines, loaded, err := lc.GetLoaded(ctx, func(ctx context.Context) ([]string, error) {
		got, err := b.Store.AgentsSeen(ctx, repo)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(got))
		for _, a := range got {
			j, err := json.Marshal(a)
			if err != nil {
				return nil, err
			}
			out = append(out, string(j))
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	if !loaded {
		return nil, ErrLoading
	}
	out := make([]Agent, 0, len(lines))
	for _, l := range lines {
		var a Agent
		if err := json.Unmarshal([]byte(l), &a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}
