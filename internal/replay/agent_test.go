package replay

import (
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
)

// A change from a fork is never an agent's, whatever its branch or author.
// (What counts as a fork is the adapter's to say: FromFork is true too when
// the host can't tell.)
func TestIsAgentForks(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Agents.Authors = []string{"build-bot"}
	cases := map[string]struct {
		branch, author string
		bot, fork      bool
		want           bool
	}{
		"fork with a claude/ branch":         {"claude/x", "alex", false, true, false},
		"fork by a listed author":            {"feature", "build-bot", false, true, false},
		"fork by an app bot":                 {"feature", "my-agent[bot]", true, true, false},
		"same repository":                    {"claude/x", "alex", false, false, true},
		"same repository, a person's branch": {"feature", "alex", false, false, false},
	}
	for name, c := range cases {
		ch := codehost.Change{Head: c.branch, AuthorLogin: c.author, AuthorIsBot: c.bot, FromFork: c.fork}
		if got := IsAgent(ch, cfg); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

func TestIsAgent(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Agents.Authors = []string{"build-bot"}
	cases := map[string]struct {
		branch, author string
		want           bool
	}{
		"branch prefix":   {"claude/x", "alex", true},
		"configured user": {"feature", "build-bot", true},
		"app bot":         {"feature", "my-agent[bot]", true},
		"dependabot":      {"deps", "dependabot[bot]", false},
		"person":          {"feature", "alex", false},
	}
	for name, c := range cases {
		if got := IsAgent(codehost.Change{Head: c.branch, AuthorLogin: c.author}, cfg); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

// IsListedAgent counts only agent branch prefixes and agents.authors, never
// other apps' bots or a fork.
func TestIsListedAgent(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Agents.Authors = []string{"build-bot"}
	cases := map[string]struct {
		branch, author string
		fork           bool
		want           bool
	}{
		"agent branch":      {"claude/x", "alex", false, true},
		"listed author":     {"feature", "Build-Bot", false, true},
		"other app's bot":   {"renovate/x", "renovate[bot]", false, false},
		"a person's branch": {"feature", "alex", false, false},
		"a fork":            {"claude/x", "alex", true, false},
	}
	for name, c := range cases {
		if got := IsListedAgent(codehost.Change{Head: c.branch, AuthorLogin: c.author, FromFork: c.fork}, cfg); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}
