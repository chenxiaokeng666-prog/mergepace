package replay

import (
	"strings"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
)

// IsAgent reports whether a change (pull request) looks like an agent's, from its
// branch name or author. A pull request from a fork never does, whatever its
// branch or author: anyone can name a branch claude/x in their own fork.
// cfg is the settings in force for the pull request's repository
// (settings.Settings.Apply), so the repository's own agent branch prefixes
// and accounts count along with the server's.
func IsAgent(c codehost.Change, cfg config.Config) bool {
	if c.FromFork {
		return false
	}
	for _, pre := range cfg.Agents.BranchPrefixes {
		if pre != "" && strings.HasPrefix(c.Head, pre) {
			return true
		}
	}
	for _, a := range cfg.Agents.Authors {
		if strings.EqualFold(a, c.AuthorLogin) {
			return true
		}
	}
	return strings.HasSuffix(c.AuthorLogin, "[bot]") && !strings.HasPrefix(c.AuthorLogin, "dependabot")
}

// IsListedAgent reports whether a pull request comes from an agent the
// repository names: an agent branch prefix or an account in agents.authors,
// never from a fork. Unlike IsAgent it doesn't count other apps' bots
// (a dependency updater, a CI app …): Mergepace merges only these
// pull requests itself (config.Config.Merging).
func IsListedAgent(c codehost.Change, cfg config.Config) bool {
	if c.FromFork {
		return false
	}
	for _, pre := range cfg.Agents.BranchPrefixes {
		if pre != "" && strings.HasPrefix(c.Head, pre) {
			return true
		}
	}
	for _, a := range cfg.Agents.Authors {
		if strings.EqualFold(a, c.AuthorLogin) {
			return true
		}
	}
	return false
}
