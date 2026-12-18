package digest

import (
	"strings"
	"testing"
)

// #4849: the digest's address goes through the shared check, so a refusal
// says what to do next with the digest's own example, and localhost is
// refused as the calls refuse it.
func TestCheckURLSaysWhatToDoNext(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"http://example.com/digest": "give the full https:// address, e.g. https://example.com/digest",
		"https://localhost/digest":  "the address points to this computer (localhost); give a public one, or ask whoever runs this Mergepace server to allow it",
		"https://u:p@example.com/x": "take the user name and password out of the address, so it reads like https://example.com/digest",
		"https://example.com/​x":    "paste it again on one line",
	} {
		if err := CheckURL(raw); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckURL(%q) = %v, want %q", raw, err, want)
		}
	}
}
