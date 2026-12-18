package settings

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

func team(docs string, watch []string, notes string) config.Config {
	c := config.Default()
	c.DocsTasks, c.Docs.Watch, c.ReleaseNotes = docs, watch, notes
	return c
}

func TestApplyTeamSettingsOverServer(t *testing.T) {
	base := team("on", []string{"cmd/**"}, "weekly")
	got := Settings{Label: "x", DocsTasks: "off", DocsWatch: []string{"internal/**"}, ReleaseNotes: "every_20_merges", ReleaseNotesPath: "NEWS.md"}.Apply(base)
	if got.DocsTasks != "off" || got.DocsTasksOn() || got.Docs.Watch[0] != "internal/**" || got.ReleaseNotes != "every_20_merges" || got.ReleaseNotesPath != "NEWS.md" {
		t.Errorf("applied %+v", got)
	}
	kept := Settings{Label: "x"}.Apply(base)
	if !kept.DocsTasksOn() || kept.ReleaseNotes != "weekly" {
		t.Errorf("empty settings must keep the server's: %+v", kept)
	}
}

func TestUnreadableTeamValueCountsAsOff(t *testing.T) {
	c := Settings{Label: "x", DocsTasks: "maybe", DocsWatch: []string{"cmd/**"}, ReleaseNotes: "every_3_merges"}.Apply(config.Default())
	if c.DocsTasksOn() {
		t.Error("docs tasks on for a value that can't be read")
	}
	if _, _, on := c.ReleaseNotesEvery(); on {
		t.Error("release notes on for a value that can't be read")
	}
}

func TestValidateTeam(t *testing.T) {
	base := Settings{Repo: "a/b", Label: "x", MinAgents: 1, MaxAgents: 2, TargetMergeHours: 4, ClaimMinutes: 60}
	for _, c := range []struct {
		name string
		edit func(*Settings)
		bad  bool
	}{
		{"ok", func(s *Settings) { s.DocsTasks, s.DocsWatch, s.ReleaseNotes = "on", []string{"cmd/**"}, "weekly" }, false},
		{"docs value", func(s *Settings) { s.DocsTasks = "maybe" }, true},
		{"absolute folder", func(s *Settings) { s.DocsWatch = []string{"/etc"} }, true},
		{"too many", func(s *Settings) { s.DocsWatch = strings.Split(strings.Repeat("a,", 21), ",")[:21] }, true},
		{"notes value", func(s *Settings) { s.ReleaseNotes = "every_3_merges" }, true},
		{"notes file glob", func(s *Settings) { s.ReleaseNotes, s.ReleaseNotesPath = "weekly", "*.md" }, true},
	} {
		s := base
		c.edit(&s)
		if err := s.Clean().Validate(); (err != nil) != c.bad {
			t.Errorf("%s: err %v, bad %v", c.name, err, c.bad)
		}
	}
}

func TestTeamLooser(t *testing.T) {
	w := []string{"cmd/**"}
	for _, c := range []struct {
		name     string
		was, now config.Config
		want     int
	}{
		{"nothing", team("off", nil, "off"), team("off", nil, "off"), 0},
		{"docs on", team("off", w, "off"), team("on", w, "off"), 1},
		{"on without watch is still off", team("off", nil, "off"), team("on", nil, "off"), 0},
		{"docs off", team("on", w, "off"), team("off", w, "off"), 0},
		{"watch more", team("on", w, "off"), team("on", []string{"cmd/**", "internal/**"}, "off"), 1},
		{"watch fewer", team("on", []string{"cmd/**", "internal/**"}, "off"), team("on", w, "off"), 0},
		{"notes on", team("off", nil, "off"), team("off", nil, "weekly"), 1},
		{"notes sooner", team("off", nil, "every_50_merges"), team("off", nil, "every_20_merges"), 1},
		{"notes later", team("off", nil, "every_20_merges"), team("off", nil, "every_50_merges"), 0},
		{"unreadable is off", team("off", nil, "weekly"), team("off", nil, "soon"), 0},
		{"both", team("off", w, "off"), team("on", w, "weekly"), 2},
	} {
		if got := TeamLooser(c.was, c.now); len(got) != c.want {
			t.Errorf("%s: %v, want %d lines", c.name, got, c.want)
		}
	}
}

func TestStoreDocs(t *testing.T) {
	base := team("off", []string{"cmd/**"}, "off")
	s := &Store{Base: base}
	if p, w := s.Docs("a/b"); len(p) != 2 || len(w) != 1 || w[0] != "cmd/**" {
		t.Errorf("server's: %v %v", p, w)
	}
	st := From("a/b", base)
	st.DocsWatch, st.DocsPaths = []string{"web/**"}, []string{"guide/**"}
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	if p, w := s.Docs("a/b"); p[0] != "guide/**" || w[0] != "web/**" {
		t.Errorf("repository's: %v %v", p, w)
	}
}
