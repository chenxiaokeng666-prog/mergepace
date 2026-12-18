package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/prchecks"
)

// pr_checklist loads from the settings file: each line and each of the four
// pattern lists; nothing set gives the defaults; a list that can't be used
// is refused with its key named, and one in memory counts as the default.
func TestPRChecklist(t *testing.T) {
	t.Parallel()
	o := Default().PRChecklistInForce()
	if !o.Tests || !o.Docs || !o.ChangeNote || !reflect.DeepEqual(o.TestFiles, prchecks.DefaultTests) || len(o.NoteFiles) != 0 {
		t.Fatalf("defaults: %+v", o)
	}
	p := filepath.Join(t.TempDir(), ".mergepace.yml")
	file := "pr_checklist:\n  docs: false\n  code_files: [\"src/**\"]\n  test_files: [\"spec/**\"]\n  docs_files: []\n  change_note_files: [\"docs/guide/whats-new/**\"]\n"
	if err := os.WriteFile(p, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	o = c.PRChecklistInForce()
	if !o.Tests || o.Docs || !o.ChangeNote || !reflect.DeepEqual(o.CodeFiles, []string{"src/**"}) || !reflect.DeepEqual(o.TestFiles, []string{"spec/**"}) ||
		o.DocsFiles == nil || len(o.DocsFiles) != 0 || !reflect.DeepEqual(o.NoteFiles, []string{"docs/guide/whats-new/**"}) {
		t.Fatalf("loaded: %+v", o)
	}
	bad := filepath.Join(t.TempDir(), ".mergepace.yml")
	if err := os.WriteFile(bad, []byte("pr_checklist:\n  test_files: [\"\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "pr_checklist.test_files") {
		t.Fatalf("bad list: %v", err)
	}
	unknown := filepath.Join(t.TempDir(), ".mergepace.yml")
	if err := os.WriteFile(unknown, []byte("pr_checklist:\n  tests_files: [a]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(unknown); err == nil {
		t.Fatal("a misspelled key was taken")
	}
	mem := Default()
	mem.PRChecklist.DocsFiles = []string{"  "}
	if got := mem.PRChecklistInForce().DocsFiles; !reflect.DeepEqual(got, prchecks.DefaultDocs) {
		t.Fatalf("unreadable in memory: %v", got)
	}
}
