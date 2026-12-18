package config

import (
	"os"
	"path/filepath"
	"testing"
)

// pace.max_open_per_folder (#6451): 2 unless set, 1 to 100, and a value out
// of range reads as the strictest.
func TestMaxOpenPerFolder(t *testing.T) {
	t.Parallel()
	c := Default()
	if c.Pace.MaxOpenPerFolder != 2 || c.OpenPerFolder() != 2 {
		t.Errorf("default %d", c.Pace.MaxOpenPerFolder)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, -1, MaxMaxOpenPerFolder + 1} {
		c.Pace.MaxOpenPerFolder = n
		if c.Validate() == nil {
			t.Errorf("%d: Validate took it", n)
		}
	}
	c.Pace.MaxOpenPerFolder = 0
	if c.OpenPerFolder() != DefaultMaxOpenPerFolder {
		t.Error("0 is the default")
	}
	c.Pace.MaxOpenPerFolder = 500
	if c.OpenPerFolder() != MinMaxOpenPerFolder {
		t.Error("out of range is the strictest")
	}
}

// routing.folders_first (#6680): on unless the file says false, and the
// server can lock it, with a stricter direction.
func TestFoldersFirst(t *testing.T) {
	t.Parallel()
	if !Default().FoldersFirstOn() {
		t.Error("default: want on")
	}
	p := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(p, []byte("routing:\n  folders_first: false\nlock:\n  routing.folders_first: {mode: stricter}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.FoldersFirstOn() {
		t.Error("file says false: want off")
	}
	if got := c.Lock.Mode("routing.folders_first"); got != LockStricter {
		t.Errorf("lock mode %q, want stricter", got)
	}
}
