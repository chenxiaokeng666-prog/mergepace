package agent_test

import (
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/agent"
)

// #6587: every Claude Code run loads no MCP server from the account's or
// the folder's settings (a Mergepace connector acts as the person), even
// when the person's own arguments replace the defaults, and its
// environment turns the account's claude.ai connectors off.
func TestClaudeRunsWithoutTheAccountsConnectors(t *testing.T) {
	t.Parallel()
	a, _ := agent.For("claude")
	for _, extra := range [][]string{nil, a.Defaults(), {"--model", "opus"}} {
		if argv := a.Command(extra, "do it"); !slices.Contains(argv[:len(argv)-2], "--strict-mcp-config") {
			t.Errorf("extra %q: argv %q has no --strict-mcp-config before the task", extra, argv)
		}
	}
	env := agent.RunEnv(a)
	if env["ENABLE_CLAUDEAI_MCP_SERVERS"] != "false" {
		t.Errorf("env %v", env)
	}
	env["ENABLE_CLAUDEAI_MCP_SERVERS"] = "true"
	if agent.RunEnv(a)["ENABLE_CLAUDEAI_MCP_SERVERS"] != "false" {
		t.Error("RunEnv returned a shared map")
	}
	// The option the command has is one Looser knows, so it never counts
	// as looser.
	if l := a.Looser(append(a.Defaults(), "--strict-mcp-config")); len(l) != 0 {
		t.Errorf("looser %q", l)
	}
}

// An adapter with no variables of its own gives none.
func TestRunEnvWithoutEnver(t *testing.T) {
	t.Parallel()
	a, _ := agent.For("codex")
	if env := agent.RunEnv(a); env != nil {
		t.Errorf("codex env %v", env)
	}
	if env := agent.RunEnv(nil); env != nil {
		t.Errorf("nil adapter env %v", env)
	}
}
