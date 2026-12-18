package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoCreateLabel(t *testing.T) {
	for _, c := range []struct {
		name, file string
		want, err  bool
	}{
		{"empty", "", false, false},
		{"no section", "alerts:\n  issue: true\n", false, false},
		{"on", CreateLabelLines, true, false},
		{"on with the status issue", StatusIssueLines + CreateLabelLines, true, false},
		{"flow style", "tasks: {create_label: true}\n", true, false},
		{"off", "tasks:\n  create_label: false\n", false, false},
		{"other task keys", "tasks:\n  label: ready\n  something_new: 2\n", false, false},
		{"not a bool", "tasks:\n  create_label: maybe\n", false, true},
		{"not a mapping", "tasks: true\n", false, true},
		{"broken yaml", "tasks: [\n", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			on, err := RepoCreateLabel([]byte(c.file))
			if (err != nil) != c.err {
				t.Fatalf("err = %v, want error %v", err, c.err)
			}
			if on != c.want {
				t.Fatalf("on = %v, want %v", on, c.want)
			}
		})
	}
	if _, err := RepoCreateLabel(make([]byte, maxRepoFile+1)); err == nil {
		t.Fatal("a file over the limit should be an error")
	}
}

// The server's own file accepts the key (one file can serve as both), but
// it is off unless set.
func TestCreateLabelAcceptedAndOffByDefault(t *testing.T) {
	if Default().Tasks.CreateLabel {
		t.Fatal("tasks.create_label must be off by default")
	}
	p := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(p, []byte(CreateLabelLines), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _, err := LoadFile(p, true)
	if err != nil || !c.Tasks.CreateLabel {
		t.Fatalf("LoadFile: %v, create_label %v", err, c.Tasks.CreateLabel)
	}
}

// The change offered for an existing file never adds a second tasks:
// section, which would make the whole file unreadable.
func TestCreateLabelChange(t *testing.T) {
	for _, c := range []struct {
		name, file, how, lines string
		err                    bool
	}{
		{"empty", "", LabelAddLines, CreateLabelLines, false},
		{"no tasks section", "alerts:\n  issue: true\n", LabelAddLines, CreateLabelLines, false},
		{"tasks section", "tasks:\n  label: ready\n", LabelAddUnder, "  create_label: true\n", false},
		{"tasks indented by four", "tasks:\n    focus: [ui]\n", LabelAddUnder, "    create_label: true\n", false},
		{"empty tasks", "tasks:\nalerts:\n  issue: true\n", LabelAddUnder, "  create_label: true\n", false},
		{"flow tasks", "tasks: {label: ready}\n", LabelAddUnder, "create_label: true", false},
		{"already there, off", "tasks:\n  create_label: false\n", LabelSetTrue, "create_label: true", false},
		{"broken yaml", "tasks: [\n", "", "", true},
		{"tasks twice", "tasks:\n  label: a\ntasks:\n  focus: [b]\n", "", "", true},
		{"not a mapping", "- a\n", "", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			how, lines, err := CreateLabelChange([]byte(c.file))
			if (err != nil) != c.err || how != c.how || lines != c.lines {
				t.Fatalf("got %q %q %v, want %q %q error %v", how, lines, err, c.how, c.lines, c.err)
			}
			if err != nil || how != LabelAddUnder || strings.HasPrefix(lines, "create_label") {
				return
			}
			// Added under the section, as the page says, the file reads
			// as on.
			fixed := strings.Replace(c.file, "tasks:\n", "tasks:\n"+lines, 1)
			if on, err := RepoCreateLabel([]byte(fixed)); err != nil || !on {
				t.Fatalf("after the change %q: on %v, err %v", fixed, on, err)
			}
		})
	}
}
