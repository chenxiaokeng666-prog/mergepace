package setupcheck

import (
	"strings"
	"testing"
)

func TestDroppedStatusRow(t *testing.T) {
	t.Parallel()
	r, ok := DroppedStatusRow("ci", "octo-ci")
	if !ok || r.Key != KeyDroppedStatus || r.State != Problem {
		t.Fatalf("row: %+v %v", r, ok)
	}
	if !strings.Contains(r.Title, "octo-ci") || !strings.Contains(r.Detail, "ci") || r.StatusName != "ci" || r.StatusAccount != "octo-ci" {
		t.Errorf("row doesn't name the pair: %+v", r)
	}
	for _, c := range [][2]string{{"", "octo-ci"}, {"ci", ""}} {
		if _, ok := DroppedStatusRow(c[0], c[1]); ok {
			t.Errorf("row for %q: want none", c)
		}
	}
}
