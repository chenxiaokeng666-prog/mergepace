package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/web/pagewait"
)

// The page tests expect whole pages: the short waits that make a page say
// "still reading" are patient here, set once before any test runs (#6004).
// A wait kept in a variable for tests is made patient here too; a test of
// the "still reading" answer sets its own short wait.
func init() {
	pagewait.Patient()
	rulesPageWait = patientPageWait
}

func TestPageWait(t *testing.T) {
	t.Parallel()

	if !pagewait.IsPatient() || pageWait(labelsWaitDefault) != patientPageWait {
		t.Errorf("this package's tests don't wait patiently")
	}
}
