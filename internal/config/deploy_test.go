package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// deploy.workflow is read from a repository's own file: a plain workflow
// file name, or nothing; anything else is an error, which the caller reads
// as nothing set (the code host's deployments).
func TestRepoDeploy(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, want string
		bad        bool
	}{
		{file: "", want: ""},
		{file: "tasks:\n  label: x\n", want: ""},
		{file: "deploy:\n  workflow: deploy.yml\n", want: "deploy.yml"},
		{file: "deploy:\n  workflow: release-prod.yaml\n", want: "release-prod.yaml"},
		{file: "deploy:\n  workflow:\n", want: ""},
		{file: "deploy: yes\n", bad: true},
		{file: "deploy:\n  workflow: .github/workflows/deploy.yml\n", bad: true},
		{file: "deploy:\n  workflow: ../deploy.yml\n", bad: true},
		{file: "deploy:\n  workflow: deploy\n", bad: true},
		{file: "deploy:\n  workflow: [a.yml]\n", bad: true},
		{file: "deploy:\n  workflow: 12\n", bad: true},
		{file: "deploy:\n  workfow: deploy.yml\n", bad: true},
		{file: "deploy: [\n", bad: true},
		{file: "deploy:\n  workflow: " + strings.Repeat("a", maxRepoFile) + ".yml\n", bad: true},
	} {
		d, err := RepoDeploy([]byte(c.file))
		if c.bad {
			if err == nil || d.Workflow != "" {
				t.Errorf("%q: got %+v, %v; want an error and nothing set", c.file, d, err)
			}
			continue
		}
		if err != nil || d.Workflow != c.want {
			t.Errorf("%q: got %q, %v; want %q", c.file, d.Workflow, err, c.want)
		}
	}
}

// The server's file accepts the section too (one file can be both), and a
// bad value there stops it like any other bad value.
func TestServerFileAcceptsDeploy(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, FileName)
	if err := os.WriteFile(p, []byte("deploy:\n  workflow: deploy.yml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil || c.Deploy.Workflow != "deploy.yml" {
		t.Fatalf("got %+v, %v", c.Deploy, err)
	}
	if err := os.WriteFile(p, []byte("deploy:\n  workflow: a/b.yml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "deploy.workflow") {
		t.Fatalf("a folder in deploy.workflow: %v", err)
	}
}
