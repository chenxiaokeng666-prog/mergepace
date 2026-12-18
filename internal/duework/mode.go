package duework

import (
	"fmt"
	"strings"
)

// EnvVar names the setting that picks the Mode.
const EnvVar = "MERGEPACE_BACKGROUND"

// Mode is how a server runs its background work.
type Mode string

const (
	// Always runs background work on timers, for a server that has CPU
	// all the time. It is the default.
	Always Mode = "always"
	// Requests runs background work only from requests (ticks and a
	// slice of each request), for a host that gives CPU only while a
	// request is in flight.
	Requests Mode = "requests"
)

// ParseMode reads a MERGEPACE_BACKGROUND value: empty is Always; any
// value other than always or requests (in any case, spaces around it
// ignored) is an error that names both choices.
func ParseMode(s string) (Mode, error) {
	switch v := strings.ToLower(strings.TrimSpace(s)); v {
	case "":
		return Always, nil
	case string(Always), string(Requests):
		return Mode(v), nil
	}
	return "", fmt.Errorf("%s is %q: use %s or %s", EnvVar, s, Always, Requests)
}

// ModeFromEnv is ParseMode of MERGEPACE_BACKGROUND as getenv (os.Getenv
// outside tests) gives it.
func ModeFromEnv(getenv func(string) string) (Mode, error) {
	return ParseMode(getenv(EnvVar))
}
