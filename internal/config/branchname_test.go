package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBranchNameError(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"", DefaultBranchName, "{issue}-{slug}", "users/bot/{type}-{issue}", "{type}/{task}", "x/{issue}"} {
		if err := BranchNameError(p); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
	for _, c := range []struct{ pattern, reason string }{
		{"{type}/{slug}", "{issue} or {task}"},
		{"fixed-name", "{issue} or {task}"},
		{"{type}/{issue}/../{slug}", `".."`},
		{"{type}~{issue}", `"~"`},
		{"{type}^{issue}", `"^"`},
		{"{type}:{issue}", `":"`},
		{"{type} {issue}", "space"},
		{"-{issue}", `starts with "-"`},
		{"/{issue}", `starts with "/"`},
		{"{type}/{issue}.lock", ".lock"},
		{"{type}/{issue}/", `ends with "/"`},
		{"{type}/{issue}-{what}", "{what} is not a placeholder"},
		{"{type}/{issue}}", "not in a placeholder"},
		{"{type}/{issue}-{slug", "not in a placeholder"},
		{strings.Repeat("a", MaxBranchName) + "{issue}", "at most"},
	} {
		err := BranchNameError(c.pattern)
		if err == nil || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%q: got %v, want a reason with %q", c.pattern, err, c.reason)
		}
	}
}

func TestBranchNameOrDefault(t *testing.T) {
	t.Parallel()
	if got := BranchNameOrDefault("{issue}-{slug}"); got != "{issue}-{slug}" {
		t.Errorf("got %q", got)
	}
	for _, bad := range []string{"", "{slug}", "a b{issue}"} {
		if got := BranchNameOrDefault(bad); got != DefaultBranchName {
			t.Errorf("%q gave %q", bad, got)
		}
	}
}

func TestBranchTypesError(t *testing.T) {
	t.Parallel()
	if err := BranchTypesError(map[string]string{"enhancement": "feat", "Polish:": "style", "security": "fix"}); err != nil {
		t.Errorf("good map refused: %v", err)
	}
	for _, c := range []struct {
		m      map[string]string
		reason string
	}{
		{map[string]string{"a": "Feat"}, "a-z, 0-9"},
		{map[string]string{"a": ""}, "1 to 20"},
		{map[string]string{"a": strings.Repeat("x", 21)}, "1 to 20"},
		{map[string]string{"a": "fe at"}, "a-z, 0-9"},
		{map[string]string{" ": "fix"}, "empty"},
		{map[string]string{strings.Repeat("k", 61): "fix"}, "at most"},
	} {
		if err := BranchTypesError(c.m); err == nil || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%v: got %v, want %q", c.m, err, c.reason)
		}
	}
	got := CleanBranchTypes(map[string]string{"ok": "fix", "bad": "No!"})
	if len(got) != 1 || got["ok"] != "fix" {
		t.Errorf("CleanBranchTypes = %v", got)
	}
}

func TestBranchNameFromFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	write := func(s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Load(path)
	if err != nil || c.Agents.BranchName != DefaultBranchName || len(c.Agents.BranchTypes) != 0 {
		t.Fatalf("no file: %q %v %v", c.Agents.BranchName, c.Agents.BranchTypes, err)
	}
	write("agents:\n  branch_name: \"{issue}-{slug}\"\n  branch_types:\n    enhancement: feat\n    \"Polish:\": style\n")
	c, err = Load(path)
	if err != nil || c.Agents.BranchName != "{issue}-{slug}" || c.Agents.BranchTypes["Polish:"] != "style" {
		t.Fatalf("got %q %v %v", c.Agents.BranchName, c.Agents.BranchTypes, err)
	}
	write("agents:\n  branch_name: \"{type}/{slug}\"\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "agents.branch_name") || !strings.Contains(err.Error(), "{issue} or {task}") {
		t.Errorf("a pattern with no {issue}: %v", err)
	}
	write("agents:\n  branch_types:\n    a: Bad\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "agents.branch_types") {
		t.Errorf("a bad type: %v", err)
	}
}
