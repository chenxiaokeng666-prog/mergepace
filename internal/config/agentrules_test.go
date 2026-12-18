package config

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules"
)

// The server's rules for agents: the starter rules unless the file sets
// agent_rules; agent_rules: [] turns them off; blocks are read trimmed, and
// a file over the limits is refused in plain words.
func TestAgentRules(t *testing.T) {
	t.Parallel()
	if got := Default().AgentRules; !reflect.DeepEqual(got, agentrules.Starter()) {
		t.Fatalf("default = %+v, want the starter rules", got)
	}
	c, err := parse(Default(), FileName, []byte("pace:\n  max_agents: 4\n"))
	if err != nil || !reflect.DeepEqual(c.AgentRules, agentrules.Starter()) {
		t.Fatalf("file without agent_rules: %+v, %v", c.AgentRules, err)
	}
	c, err = parse(Default(), FileName, []byte("agent_rules: []\n"))
	if err != nil || c.AgentRules == nil || len(c.AgentRules) != 0 {
		t.Fatalf("agent_rules: []: %+v, %v", c.AgentRules, err)
	}
	c, err = parse(Default(), FileName, []byte("agent_rules:\n  - title: \" Shared base \"\n    text: |\n      Anything external goes through internal/integration.\n"))
	want := []agentrules.Block{{Title: "Shared base", Text: "Anything external goes through internal/integration."}}
	if err != nil || !reflect.DeepEqual(c.AgentRules, want) {
		t.Fatalf("own rules: %+v, %v", c.AgentRules, err)
	}
	c, err = parse(Default(), FileName, []byte("agent_rules:\n  - title: T\n    text: x\n    roles: [Planner, planner]\n"))
	if err != nil || len(c.AgentRules) != 1 || !reflect.DeepEqual(c.AgentRules[0].Roles, []string{"planner"}) {
		t.Fatalf("roles: %+v, %v", c.AgentRules, err)
	}
	for body, msg := range map[string]string{
		"agent_rules:\n  - title: \"\"\n    text: x\n":                              "has no title",
		"agent_rules:\n  - title: T\n    text: " + strings.Repeat("x", 2001) + "\n": "the most is 2,000",
		"agent_rules:\n  - title: T\n    text: x\n    roles: [deputy]\n":            "builder, reviewer, planner or improver",
		"agent_rules:\n  - title: T\n    body: x\n":                                 "body",
	} {
		if _, err := parse(Default(), FileName, []byte(body)); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("%q: %v, want %q", body, err, msg)
		}
	}
}
