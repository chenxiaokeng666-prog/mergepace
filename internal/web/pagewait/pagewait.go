// Package pagewait is how long a page waits for a slow read of the code
// host before it answers with what it holds and says it is still reading.
//
// In tests those moments run out on a busy CI runner under -race, and the
// page tests, which expect the whole page, see the "still reading" answer
// instead (#6004). So a test binary calls Patient once, before any test
// runs, and every wait read through For is then a minute. Tests of the
// "still reading" answer set their own short wait through the setting that
// wait has.
package pagewait

import "time"

// PatientWait is how long a page waits for its reads in tests.
const PatientWait = time.Minute

// patient is set by Patient, from tests only, never by the server.
var patient bool

// Patient makes every wait read through For patient. Call it from a test
// package's init, before any test runs.
func Patient() { patient = true }

// IsPatient reports whether Patient was called.
func IsPatient() bool { return patient }

// For is how long a page waits for a slow read before it answers with
// what it holds: d, or PatientWait in tests.
func For(d time.Duration) time.Duration {
	return ForPatient(patient, d)
}

// ForPatient is For with patient given: a wait shorter than PatientWait
// becomes it when patient is set.
func ForPatient(patient bool, d time.Duration) time.Duration {
	if patient && d < PatientWait {
		return PatientWait
	}
	return d
}
