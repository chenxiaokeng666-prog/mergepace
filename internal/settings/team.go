package settings

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mergepace/mergepace/internal/config"
)

// TeamLooser are the "Looser:" lines for a change from was to now (the
// settings in force before and after, put over the server's): turning docs
// tasks or release notes on, watching more folders for docs, or making
// release notes come sooner adds work for Mergepace's agents, and so adds
// starts (launch design, "A ready-made team"). A value Mergepace can't read
// counts as off, so it is never a looser line. Nil when nothing gets looser.
func TeamLooser(was, now config.Config) []string {
	var out []string
	switch wasOn, nowOn := was.DocsTasksOn(), now.DocsTasksOn(); {
	case nowOn && !wasOn:
		out = append(out, "Looser: docs tasks are on. After a merge that changes the watched folders and no docs, Mergepace makes a task for an agent, which can start one (up to 10 a day).")
	case nowOn && wasOn:
		for _, w := range now.Docs.Watch {
			if !slices.Contains(was.Docs.Watch, w) {
				out = append(out, fmt.Sprintf("Looser: docs tasks now also watch %s, so more merges make a docs task, which can start more agents.", w))
				break
			}
		}
	}
	wasWeekly, wasEvery, wasOn := was.ReleaseNotesEvery()
	nowWeekly, nowEvery, nowOn := now.ReleaseNotesEvery()
	switch {
	case nowOn && !wasOn:
		out = append(out, "Looser: release notes are on. Mergepace makes a release-notes task "+releaseWhen(nowWeekly, nowEvery)+", which can start an agent.")
	case nowOn && wasOn && (wasWeekly != nowWeekly || nowEvery < wasEvery):
		out = append(out, "Looser: release notes now come "+releaseWhen(nowWeekly, nowEvery)+", which can start more agents.")
	}
	return out
}

func releaseWhen(weekly bool, every int) string {
	if weekly {
		return "once a week"
	}
	return fmt.Sprintf("every %d merges", every)
}

// ReleaseNotesLabel is a release_notes value in plain words, for pickers.
func ReleaseNotesLabel(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "weekly" {
		return "Every week"
	}
	var n int
	if _, err := fmt.Sscanf(v, "every_%d_merges", &n); err == nil {
		return fmt.Sprintf("Every %d merges", n)
	}
	return "Off"
}

// ReleaseNotesChoices are the release_notes values the page offers.
var ReleaseNotesChoices = []string{"off", "weekly", "every_10_merges", "every_20_merges", "every_50_merges"}

// Docs gives repo's docs.paths and docs.watch in force (its saved settings
// over the server's), for Setup's docs.watch suggestion
// (setupcheck.DocsSettings).
func (s *Store) Docs(repo string) (paths, watch []string) {
	c := s.Config(repo)
	return c.Docs.Paths, c.Docs.Watch
}
