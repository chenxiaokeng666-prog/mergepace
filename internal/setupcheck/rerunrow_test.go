package setupcheck

import (
	"testing"
	"time"
)

// The row shows only while the setting is on and the last re-run was
// refused; off, never refused, or accepted since: no row.
func TestRerunRow(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)
	refused := Noted{RerunRefused: true, RerunAt: at}
	row, ok := RerunRow(true, refused)
	if !ok || row.Key != KeyRerun || row.State != Problem || row.Problem != ProblemRerunNotAllowed {
		t.Fatalf("refused: %+v, %v; want the problem row", row, ok)
	}
	if row.Title != "Re-running main's failed jobs isn't allowed" {
		t.Errorf("title %q", row.Title)
	}
	if row.Detail != "Mergepace needs the Actions: Read and write permission on this repository to re-run failed jobs once. Until then a failing run on main counts as red at once." {
		t.Errorf("detail %q", row.Detail)
	}
	for name, c := range map[string]struct {
		on bool
		n  Noted
	}{
		"setting off":    {false, refused},
		"never re-run":   {true, Noted{}},
		"accepted since": {true, Noted{RerunAt: at.Add(time.Minute)}},
		"no time":        {true, Noted{RerunRefused: true}},
	} {
		if row, ok := RerunRow(c.on, c.n); ok {
			t.Errorf("%s: row %+v, want none", name, row)
		}
	}
}
