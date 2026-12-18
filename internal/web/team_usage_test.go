package web

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// hookReads counts how many times the usage hook file is read from the
// default branch.
type hookReads struct {
	*mapFiles
	n atomic.Int32
}

func (h *hookReads) ReadFile(ctx context.Context, owner, repo, ref, path string) ([]byte, bool, error) {
	if path == usageHookPath {
		h.n.Add(1)
	}
	return h.mapFiles.ReadFile(ctx, owner, repo, ref, path)
}

// #3899: with the usage hook already on the default branch, "Set up my
// team" doesn't offer "Add the usage report", as Setup doesn't; without
// it the button shows. The hook is read once for Setup and Team together.
func TestTeamNoUsageReportWhenHookInstalled(t *testing.T) {
	t.Parallel()
	installed := map[string]string{
		usageHookPath:     usageHookScript,
		usageSettingsPath: `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":".claude/hooks/mergepace-usage.sh"}]}]}}`,
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"hook installed", installed, false},
		{"no hook", map[string]string{}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// One old run reported; the 10 runs since it didn't.
			old := store.UsageReport{ReceivedAt: time.Now().Add(-14 * time.Hour)}
			old.Repo, old.StartID, old.Kind = "acme/app", "s-0010", "final"
			site, app, browser := usageSetupApp(t, "admin", nil, "", 20, 0, 0, old)
			app.ChangeHost = newFakeChanges(map[string]string{})
			files := &hookReads{mapFiles: &mapFiles{head: "h", files: c.files}}
			app.RepoFiles = files
			get(t, browser, site.URL+"/r/acme/app/setup")
			_, b := get(t, browser, site.URL+"/r/acme/app/team?team=small_team")
			if got := strings.Contains(b, ">Add the usage report</button>"); got != c.want {
				t.Errorf("Add the usage report on Team: %v, want %v\n%s", got, c.want, b)
			}
			if n := files.n.Load(); n != 1 {
				t.Errorf("usage hook read %d times for Setup and Team, want 1", n)
			}
		})
	}
}
