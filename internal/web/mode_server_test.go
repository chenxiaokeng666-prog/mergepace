package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/settings"
)

// #3373: merging, handing out and starting still read the mode with a
// checked ID: with the ID unreadable they all hold (fail closed), while
// the page shows the mode saved.
func TestModeDecisionsHoldWhileIDUnreadable(t *testing.T) {
	t.Parallel()

	app, _ := idApp(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	var reads atomic.Int32
	app.RepoIDs = &github.RepoIDs{Fetch: func(context.Context, string, string) (string, error) {
		reads.Add(1)
		return "", errors.New("unreachable")
	}}
	if m, known := app.modeShown(context.Background(), "acme/app"); !known || m != settings.ModeFull {
		t.Fatalf("page: mode %q, %v; want Full, as saved", m, known)
	}
	if n := reads.Load(); n != 0 {
		t.Fatalf("the page read the ID %d times; want none", n)
	}
	if _, known := app.modeOf("acme/app"); known {
		t.Fatal("decision: mode known with the ID unreadable")
	}
	ans := mergeAnswer{Repo: "acme/app", Allowed: true, MergeWith: "abc"}
	app.modeMerge(&ans)
	if ans.Allowed || ans.MergeWith != "" {
		t.Errorf("merge allowed with the ID unreadable: %+v", ans)
	}
	if _, held := app.pausedResult("acme/app"); !held {
		t.Error("work handed out with the ID unreadable")
	}
	if app.StartsPausedWhy("acme/app") == "" {
		t.Error("agents start with the ID unreadable")
	}
	if reads.Load() == 0 {
		t.Error("the decisions didn't read the ID from the code host")
	}
}

// The server file's mode: (#1160) is every repository's mode until levels
// are read: stricter keeps the stricter of it and a repository's saved
// mode, open lets a repository's saved mode stand, and one that saved none
// follows the server's. Unset is Full, as before.
func TestServerFileMode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, lock, saved, want string
	}{
		{"stricter, saved Full", config.LockStricter, settings.ModeFull, settings.ModeHandOut},
		{"stricter, saved Watch only", config.LockStricter, settings.ModeWatch, settings.ModeWatch},
		{"stricter, none saved", config.LockStricter, "", settings.ModeHandOut},
		{"open, none saved", config.LockOpen, "", settings.ModeHandOut},
		{"open, saved Full", config.LockOpen, settings.ModeFull, settings.ModeFull},
		{"open, saved Watch only", config.LockOpen, settings.ModeWatch, settings.ModeWatch},
		{"locked, saved Full", config.LockLocked, settings.ModeFull, settings.ModeHandOut},
		{"stricter, saved one it can't read", config.LockStricter, "sideways", settings.ModeWatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			app := fileModeSite(t, config.ModeHandOutWork, tc.lock)
			if tc.saved != "" {
				setModeForTest(t, app, "acme/app", tc.saved)
			}
			if m, known := app.modeOf("acme/app"); m != tc.want || !known {
				t.Errorf("modeOf = %s, %v; want %s", m, known, tc.want)
			}
			if m, known := app.modeShown(context.Background(), "acme/app"); m != tc.want || !known {
				t.Errorf("modeShown = %s, %v; want %s", m, known, tc.want)
			}
		})
	}
	t.Run("unset is Full", func(t *testing.T) {
		t.Parallel()
		_, app, _ := mergeSite(t)
		if m, _ := app.modeOf("acme/app"); m != settings.ModeFull {
			t.Errorf("modeOf = %s, want full", m)
		}
	})
	t.Run("Hand out work holds merges", func(t *testing.T) {
		t.Parallel()
		app := fileModeSite(t, config.ModeHandOutWork, config.LockOpen)
		ans := mergeAnswer{Repo: "acme/app", Allowed: true}
		app.modeMerge(&ans)
		if ans.Allowed {
			t.Error("can_merge allowed a merge in the server's Hand out work")
		}
	})
}

// With no settings store, every repository is in the server file's mode.
func TestServerFileModeWithoutSettings(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{config.ModeWatchOnly, config.ModeHandOutWork, config.ModeFull, ""} {
		app := fileModeSite(t, mode, config.LockOpen)
		app.Settings = nil
		want := config.Config{Mode: mode}.ServerMode()
		if m, known := app.modeOf("acme/app"); m != want || !known {
			t.Errorf("%q: modeOf = %s, %v; want %s", mode, m, known, want)
		}
		if m, known := app.modeShown(context.Background(), "acme/app"); m != want || !known {
			t.Errorf("%q: modeShown = %s, %v; want %s", mode, m, known, want)
		}
		if m, known := app.modeFrom(settings.Settings{}, nil); m != want || !known {
			t.Errorf("%q: modeFrom = %s, %v; want %s", mode, m, known, want)
		}
	}
}

// Picking a mode the server file's lock.mode doesn't allow is refused with
// what to do, and nothing is saved; under open, a repository that follows
// the server's mode can pick its own (#1160).
func TestSetModeUnderServerFileLock(t *testing.T) {
	t.Parallel()
	by := heldBy{login: "octo", id: 7}
	for _, tc := range []struct{ lock, want string }{
		{config.LockStricter, "This server's settings keep every repository in Hand out work or stricter."},
		{config.LockLocked, "Locked by this server's settings: every repository is in Hand out work."},
	} {
		app := fileModeSite(t, config.ModeHandOutWork, tc.lock)
		lines := settings.ModeLooser(settings.ModeHandOut, settings.ModeFull)
		_, err := app.setMode(context.Background(), "acme/app", by, settings.ModeFull, looserKey(lines))
		var me *modeErr
		if !errors.As(err, &me) || !strings.HasPrefix(me.msg, tc.want) {
			t.Errorf("%s: %v, want %q", tc.lock, err, tc.want)
		}
		if st, _ := app.Settings.Get("acme/app"); st.Mode != "" {
			t.Errorf("%s: saved %q over the lock", tc.lock, st.Mode)
		}
		if m, _ := app.modeOf("acme/app"); m != settings.ModeHandOut {
			t.Errorf("%s: mode %s, want hand_out_work", tc.lock, m)
		}
	}

	app := fileModeSite(t, config.ModeHandOutWork, config.LockOpen)
	lines := settings.ModeLooser(settings.ModeHandOut, settings.ModeFull)
	if changed, err := app.setMode(context.Background(), "acme/app", by, settings.ModeFull, looserKey(lines)); err != nil || !changed {
		t.Fatalf("open, Full: %v %v", changed, err)
	}
	if m, _ := app.modeOf("acme/app"); m != settings.ModeFull {
		t.Errorf("open: mode %s after picking Full", m)
	}
}

// The server file's modes are a repository's (config can't import
// settings, so they are written twice).
func TestFileModesAreRepositoryModes(t *testing.T) {
	t.Parallel()
	if fmt.Sprint(config.ModeLevels) != fmt.Sprint(settings.Modes) {
		t.Errorf("config.ModeLevels %v, settings.Modes %v", config.ModeLevels, settings.Modes)
	}
}

// A new repository still starts in Watch only under a looser server file
// mode: (#1160), recorded as a change from the server's mode; under a
// server already in Watch only, nothing changes in force, so no change is
// recorded, but the repository's own Watch only is still saved.
func TestNewRepositoryUnderServerFileMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ server, detail string }{
		{config.ModeHandOutWork, "hand_out_work watch_only"},
		{config.ModeWatchOnly, ""},
	} {
		s, _, page, _, _ := watchApp(t)
		s.Config.Mode = tc.server
		page("/installed?setup_action=install&installation_id=7")
		if m, known := s.modeOf("acme/app"); !known || m != settings.ModeWatch {
			t.Errorf("%s: mode %q (known %v), want Watch only", tc.server, m, known)
		}
		if st, _ := s.Settings.Get("acme/app"); st.Mode != settings.ModeWatch {
			t.Errorf("%s: saved mode %q, want watch_only", tc.server, st.Mode)
		}
		ch := modeChanges(s)
		switch {
		case tc.detail == "" && len(ch) != 0:
			t.Errorf("%s: mode changes %+v, want none", tc.server, ch)
		case tc.detail != "" && (len(ch) != 1 || ch[0].Detail != tc.detail):
			t.Errorf("%s: mode changes %+v, want %q", tc.server, ch, tc.detail)
		}
	}
}
