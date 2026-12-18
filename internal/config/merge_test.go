package config

import (
	"strings"
	"testing"
)

func TestMergeSettingsNoFile(t *testing.T) {
	t.Parallel()
	out, already, err := MergeSettings(nil, false, StartEventSetting)
	if err != nil || len(already) != 0 {
		t.Fatalf("%v %v", already, err)
	}
	if string(out) != "launch:\n  start_event: true\n" {
		t.Fatalf("got %q", out)
	}
	// An empty file is the same as none.
	out2, _, _ := MergeSettings([]byte("\n"), true, CreateLabelSetting)
	if string(out2) != CreateLabelLines {
		t.Fatalf("got %q", out2)
	}
}

func TestMergeSettingsKeepsWhatIsThere(t *testing.T) {
	t.Parallel()
	old := "# Our rules\nmerge:\n  # keep this\n  tests: strict # why\nlaunch:\n  mode: manual\ntasks:\n"
	out, already, err := MergeSettings([]byte(old), true, StartEventSetting, CreateLabelSetting)
	if err != nil || len(already) != 0 {
		t.Fatalf("%v %v", already, err)
	}
	for _, want := range []string{"# Our rules", "# keep this", "tests: strict # why", "mode: manual", "start_event: true", "create_label: true"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if !RepoStartEvent(out) {
		t.Errorf("start event not read as on:\n%s", out)
	}
	if on, err := RepoCreateLabel(out); err != nil || !on {
		t.Errorf("create_label %v %v\n%s", on, err, out)
	}
	// Running it again on its own result adds nothing.
	again, _, err := MergeSettings(out, true, StartEventSetting, CreateLabelSetting)
	if err != nil || string(again) != string(out) {
		t.Fatalf("second run changed it: %v\n%s", err, again)
	}
}

func TestMergeSettingsNeverChangesAValue(t *testing.T) {
	t.Parallel()
	old := "launch:\n  start_event: false\n"
	out, already, err := MergeSettings([]byte(old), true, StartEventSetting)
	if err != nil || string(out) != old {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(already) != 1 || already[0].Now != "false" || already[0].Setting.Dotted() != "launch.start_event" {
		t.Fatalf("already %+v", already)
	}
	// Set to true already: nothing to add, nothing reported.
	same := "launch: {start_event: true}\n"
	out, already, err = MergeSettings([]byte(same), true, StartEventSetting)
	if err != nil || string(out) != same || len(already) != 0 {
		t.Fatalf("%v %v %q", err, already, out)
	}
}

func TestMergeSettingsInvalid(t *testing.T) {
	t.Parallel()
	for name, old := range map[string]string{
		"not yaml":     "launch: [unclosed\n",
		"key twice":    "launch:\n  mode: a\nlaunch:\n  mode: b\n",
		"not settings": "- one\n- two\n",
		"section":      "launch: yes\n",
	} {
		if out, _, err := MergeSettings([]byte(old), true, StartEventSetting); err == nil {
			t.Errorf("%s: no error, got %q", name, out)
		}
	}
	big := strings.Repeat("# x\n", maxRepoFile)
	if _, _, err := MergeSettings([]byte(big), true, StartEventSetting); err == nil {
		t.Error("too large: no error")
	}
}
