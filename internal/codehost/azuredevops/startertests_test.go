package azuredevops

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestStarterTestRun(t *testing.T) {
	t.Parallel()
	p, c, ok := codehost.StarterTestRun(&Adapter{})
	if !ok || p != "azure-pipelines.yml" {
		t.Fatalf("StarterTestRun = %q, %v", p, ok)
	}
	var doc struct {
		Trigger string `yaml:"trigger"`
		PR      struct {
			Branches struct {
				Include []string `yaml:"include"`
			} `yaml:"branches"`
		} `yaml:"pr"`
		Pool struct {
			VMImage string `yaml:"vmImage"`
		} `yaml:"pool"`
		Steps []map[string]any `yaml:"steps"`
	}
	if err := yaml.Unmarshal([]byte(c), &doc); err != nil {
		t.Fatalf("the file isn't YAML: %v", err)
	}
	if doc.Trigger != "none" || len(doc.PR.Branches.Include) != 1 || doc.PR.Branches.Include[0] != "*" {
		t.Errorf("trigger = %q, pr = %v: want none and every branch", doc.Trigger, doc.PR)
	}
	if doc.Pool.VMImage != "ubuntu-latest" {
		t.Errorf("vmImage = %q", doc.Pool.VMImage)
	}
	scripts := 0
	for _, s := range doc.Steps {
		if _, is := s["script"]; is {
			scripts++
		}
	}
	if scripts != 1 {
		t.Errorf("%d script steps, want 1", scripts)
	}
	if !strings.HasPrefix(c, "#") || !strings.Contains(c, "build validation") || !strings.Contains(c, "ignores") {
		t.Error("the top comment must say a build validation policy is needed")
	}
	if strings.Contains(c, "$(") && strings.Contains(c, "secret") {
		t.Error("the starter run must use no secrets")
	}
	for _, want := range []string{
		"go test ./...", "npm ci", "npm test", "cargo test", "python3 -m pytest",
		"requirements.txt", "make test", ".nvmrc", ".node-version", "GOTOOLCHAIN=auto",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("the file lacks %q", want)
		}
	}
	if !strings.Contains(c, "exit 1") || !strings.Contains(c, "Edit azure-pipelines.yml") {
		t.Error("with no kind found the run must fail and name the file to edit")
	}
}
