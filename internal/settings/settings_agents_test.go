package settings

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// A repository's agent lists are kept as saved: nil and empty both read
// back as nil (the server's lists alone), a set list as it was.
func TestAgentListsRoundTrip(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	for name, c := range map[string]struct {
		prefixes, authors []string
		want, wantAuthors []string
	}{
		"nil":   {nil, nil, nil, nil},
		"empty": {[]string{}, []string{"  "}, nil, nil},
		"set":   {[]string{" bot/ ", "", "ai/"}, []string{"my-agent[bot]", " Builder "}, []string{"bot/", "ai/"}, []string{"my-agent[bot]", "Builder"}},
	} {
		st := good("acme/app", now)
		st.AgentBranchPrefixes, st.AgentAuthors = c.prefixes, c.authors
		s := &Store{Base: config.Default()}
		if err := s.Set(st); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		saved, _ := s.Get("acme/app")
		b, err := json.Marshal(saved)
		if err != nil {
			t.Fatal(err)
		}
		if name != "set" && strings.Contains(string(b), "agent_") {
			t.Errorf("%s: written as %s", name, b)
		}
		var back Settings
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(back.AgentBranchPrefixes, c.want) || !reflect.DeepEqual(back.AgentAuthors, c.wantAuthors) {
			t.Errorf("%s: read back %q %q, want %q %q", name, back.AgentBranchPrefixes, back.AgentAuthors, c.want, c.wantAuthors)
		}
		// What was read back is what memory holds: Restore finds nothing to write.
		r := &Store{Base: config.Default()}
		r.Restore([]Settings{back})
		if _, differs := r.Restore([]Settings{back}); differs {
			t.Errorf("%s: restoring the saved copy differs", name)
		}
	}
	if From("acme/app", config.Default()).AgentBranchPrefixes != nil || From("acme/app", config.Default()).AgentAuthors != nil {
		t.Fatal("From set the agent lists")
	}
}

// A repository's lists are added to the server's, never in place of them:
// more pull requests count as agents', never fewer.
func TestApplyAddsAgentLists(t *testing.T) {
	base := config.Default()
	base.Agents.BranchPrefixes = []string{"claude/", "codex/"}
	base.Agents.Authors = []string{"Builder"}
	keep := append([]string(nil), base.Agents.BranchPrefixes...)
	st := good("acme/app", time.Now())

	for _, empty := range [][]string{nil, {}} {
		st.AgentBranchPrefixes, st.AgentAuthors = empty, empty
		c := st.Apply(base)
		if !reflect.DeepEqual(c.Agents.BranchPrefixes, base.Agents.BranchPrefixes) || !reflect.DeepEqual(c.Agents.Authors, base.Agents.Authors) {
			t.Fatalf("%#v: %q %q, want the server's", empty, c.Agents.BranchPrefixes, c.Agents.Authors)
		}
	}
	st.AgentBranchPrefixes = []string{"bot/", "claude/"}
	st.AgentAuthors = []string{"builder", "helper[bot]"}
	c := st.Apply(base)
	if want := []string{"claude/", "codex/", "bot/"}; !reflect.DeepEqual(c.Agents.BranchPrefixes, want) {
		t.Fatalf("prefixes %q, want %q", c.Agents.BranchPrefixes, want)
	}
	if want := []string{"Builder", "helper[bot]"}; !reflect.DeepEqual(c.Agents.Authors, want) {
		t.Fatalf("accounts %q, want %q", c.Agents.Authors, want)
	}
	if !reflect.DeepEqual(base.Agents.BranchPrefixes, keep) {
		t.Fatal("the server's list changed")
	}
	// Another repository on the same server keeps the server's lists.
	s := &Store{Base: base}
	st.Repo = "acme/app"
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	if got := s.Config("acme/other").Agents.BranchPrefixes; !reflect.DeepEqual(got, keep) {
		t.Fatalf("another repository: %q", got)
	}
	if got := s.Config("acme/app").Agents.BranchPrefixes; len(got) != 3 {
		t.Fatalf("this repository: %q", got)
	}
}

func TestValidateAgentLists(t *testing.T) {
	many := make([]string, MaxAgentEntries+1)
	for i := range many {
		many[i] = "a" + strings.Repeat("b", i)
	}
	cases := map[string]struct {
		prefixes, authors []string
		says              string
	}{
		"too many prefixes": {prefixes: many, says: "at most 20 agent branch prefixes"},
		"too many accounts": {authors: many, says: "at most 20 agent accounts"},
		"long prefix":       {prefixes: []string{strings.Repeat("x", MaxAgentEntry+1)}, says: fmt.Sprintf("1 to %d characters", MaxAgentEntry)},
		"space in prefix":   {prefixes: []string{"my bot/"}, says: "no spaces"},
		"slash first":       {prefixes: []string{"/bot"}, says: `start with "/"`},
		"control in prefix": {prefixes: []string{"bot\x00/"}, says: `The branch prefix "bot/" has an invisible or control character`},
		"zero width prefix": {prefixes: []string{"bot\u200b/"}, says: `The branch prefix "bot/" has an invisible or control character`},
		"line sep prefix":   {prefixes: []string{"bot\u2028/"}, says: `The branch prefix "bot/" has an invisible or control character`},
		"long account":      {authors: []string{strings.Repeat("x", MaxAgentEntry+1)}, says: "letters, digits and dashes"},
		"account slash":     {authors: []string{"acme/bot"}, says: `The account "acme/bot" can't be used`},
		"account space":     {authors: []string{"my bot"}, says: "may end in [bot]"},
		"only [bot]":        {authors: []string{"[bot]"}, says: "can't be used"},
		"[bot] in middle":   {authors: []string{"a[bot]b"}, says: "can't be used"},
	}
	for name, c := range cases {
		st := good("acme/app", time.Now())
		st.AgentBranchPrefixes, st.AgentAuthors = c.prefixes, c.authors
		err := st.Validate()
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it to say %q", name, err, c.says)
		}
	}
	st := good("acme/app", time.Now())
	st.AgentBranchPrefixes = many[:MaxAgentEntries]
	st.AgentAuthors = []string{"my-agent[bot]", "Builder-2", strings.Repeat("x", MaxAgentEntry)}
	if err := st.Validate(); err != nil {
		t.Fatalf("good lists refused: %v", err)
	}
	// The message says characters, and the check counts characters, not
	// bytes: 100 two-byte letters fit, 101 don't.
	st = good("acme/app", time.Now())
	st.AgentBranchPrefixes = []string{strings.Repeat("é", MaxAgentEntry)}
	if err := st.Validate(); err != nil {
		t.Fatalf("a prefix of %d characters refused: %v", MaxAgentEntry, err)
	}
	st.AgentBranchPrefixes = []string{strings.Repeat("é", MaxAgentEntry+1)}
	if err := st.Validate(); err == nil || !strings.Contains(err.Error(), "1 to 100 characters") {
		t.Fatalf("a prefix of %d characters: %v", MaxAgentEntry+1, err)
	}
}
