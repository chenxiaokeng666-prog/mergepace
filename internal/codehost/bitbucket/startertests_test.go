package bitbucket

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"gopkg.in/yaml.v3"
)

func TestStarterTestRun(t *testing.T) {
	t.Parallel()
	a := New(Config{ID: "x"})
	path, content, ok := codehost.StarterTestRun(a)
	if !ok || path != "bitbucket-pipelines.yml" {
		t.Fatalf("got %q ok=%v", path, ok)
	}
	var doc struct {
		Pipelines map[string]map[string][]struct {
			Step struct {
				Name   string   `yaml:"name"`
				Script []string `yaml:"script"`
			} `yaml:"step"`
		} `yaml:"pipelines"`
	}
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatalf("not YAML: %v", err)
	}
	if len(doc.Pipelines) != 1 {
		t.Fatalf("want only a pull-requests pipeline, got %v", doc.Pipelines)
	}
	steps := doc.Pipelines["pull-requests"]["**"]
	if len(steps) != 1 || len(steps[0].Step.Script) != 1 {
		t.Fatalf("want one step with one script, got %+v", steps)
	}
	script := steps[0].Step.Script[0]
	for _, want := range []string{
		"go test ./...", "npm ci", "npm test", "cargo test", "python -m pytest",
		"make test", ".nvmrc", ".node-version", "requirements.txt",
		"No tests found to run. Edit bitbucket-pipelines.yml", "exit 1",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	for _, bad := range []string{"deployment", "variables", "custom:", "branches:"} {
		if strings.Contains(content, bad) {
			t.Errorf("content has %q", bad)
		}
	}
}
