package pagewait

import (
	"testing"
	"time"
)

func TestForPatient(t *testing.T) {
	t.Parallel()

	if got := ForPatient(false, 250*time.Millisecond); got != 250*time.Millisecond {
		t.Errorf("server: waits %v, want the page's own 250ms", got)
	}
	if got := ForPatient(true, 250*time.Millisecond); got != PatientWait {
		t.Errorf("tests: waits %v, want %v", got, PatientWait)
	}
	if got := ForPatient(true, 2*time.Minute); got != 2*time.Minute {
		t.Errorf("tests: a longer wait became %v, want it kept", got)
	}
}
