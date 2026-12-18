package settings

import (
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

// "Most open pull requests per folder" (#6451): not set is the server's
// value, a saved one wins, and one Mergepace can't read is the strictest.
func TestOpenPerFolder(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.Pace.MaxOpenPerFolder = 5
	if got := (Settings{}).Apply(base).Pace.MaxOpenPerFolder; got != 5 {
		t.Errorf("not set: %d, want the server's 5", got)
	}
	if got := (Settings{MaxOpenPerFolder: 3}).Apply(base).Pace.MaxOpenPerFolder; got != 3 {
		t.Errorf("saved 3: %d", got)
	}
	if got := (Settings{MaxOpenPerFolder: 9999}).Apply(base).OpenPerFolder(); got != MinMaxOpenPerFolder {
		t.Errorf("unreadable: %d, want %d (the strictest)", got, MinMaxOpenPerFolder)
	}
	if got := (Settings{}).OpenPerFolderMax(); got != DefaultMaxOpenPerFolder || DefaultMaxOpenPerFolder != 2 {
		t.Errorf("default %d, want 2", got)
	}
	valid := From("acme/app", config.Default())
	valid.MaxOpenPerFolder = 3
	if err := valid.Validate(); err != nil {
		t.Errorf("3: %v", err)
	}
	for _, n := range []int{-1, MaxMaxOpenPerFolder + 1} {
		st := valid
		st.MaxOpenPerFolder = n
		if err := st.Validate(); err == nil {
			t.Errorf("%d: Validate took it", n)
		}
	}
}
