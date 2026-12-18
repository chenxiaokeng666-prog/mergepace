package gitlab

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestStarterTestRunPathAndYAML(t *testing.T) {
	t.Parallel()
	path, content, ok := codehost.StarterTestRun(&Adapter{})
	if !ok || path != ".gitlab-ci.yml" {
		t.Fatalf("StarterTestRun = %q, ok %v; want .gitlab-ci.yml, true", path, ok)
	}
	var file map[string]struct {
		Image  string              `yaml:"image"`
		Tags   []string            `yaml:"tags"`
		Rules  []map[string]string `yaml:"rules"`
		Script []string            `yaml:"script"`
	}
	if err := yaml.Unmarshal([]byte(content), &file); err != nil {
		t.Fatalf("starter file is not YAML: %v", err)
	}
	if len(file) != 1 {
		t.Fatalf("want one job, got %d", len(file))
	}
	job, ok := file["tests"]
	if !ok {
		t.Fatal("no job named tests")
	}
	if job.Image == "" || len(job.Script) == 0 {
		t.Errorf("job needs an image and a script: %+v", job)
	}
	if len(job.Tags) != 0 {
		t.Errorf("job must need no runner tags: %v", job.Tags)
	}
	if len(job.Rules) != 1 || job.Rules[0]["if"] != `$CI_PIPELINE_SOURCE == "merge_request_event"` {
		t.Errorf("job must run only for merge requests, rules: %v", job.Rules)
	}
}

func TestStarterTestRunKindsAndFailingLine(t *testing.T) {
	t.Parallel()
	_, content, _ := (&Adapter{}).StarterTestRun()
	for _, want := range []string{"go test ./...", "npm test", "cargo test", "python -m pytest", "make test", ".nvmrc", ".python-version", "go.mod"} {
		if !strings.Contains(content, want) {
			t.Errorf("starter file doesn't mention %q", want)
		}
	}
	// The last branch fails with a line naming the file to edit.
	i := strings.Index(content, "else\n        echo \"No tests found")
	if i < 0 || !strings.Contains(content[i:], ".gitlab-ci.yml") || !strings.HasSuffix(strings.TrimSpace(content[i:]), "fi") ||
		!strings.Contains(content[i:], "exit 1") {
		t.Errorf("the last branch must fail naming .gitlab-ci.yml:\n%s", content[max(i, 0):])
	}
	for _, bad := range []string{"$CI_JOB_TOKEN", "secret", "TOKEN"} {
		if strings.Contains(content, bad) {
			t.Errorf("starter file must use no secrets, found %q", bad)
		}
	}
}
