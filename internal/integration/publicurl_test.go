package integration

import (
	"strings"
	"testing"
)

func TestCheckPublicURL(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"https://example.com", "https://login.example.com/tenant/v2.0", "https://8.8.8.8/x", "https://example.com:8443/a?b=1"} {
		if err := CheckPublicURL(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "http://example.org/", "example.org", "https:///x", "https://127.0.0.1/", "https://10.0.0.1/x",
		"https://[::1]/", "https://192.168.1.1/", "https://localhost/", "https://a.localhost/", "https://user:pw@example.com/",
		"https://example.com/a b", "https://example.com/\nx", "https://example.com/#frag", "https://example.com/​x",
	} {
		err := CheckPublicURL(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if bad != "" && strings.Contains(err.Error(), bad) {
			t.Errorf("%q: the error repeats the address: %v", bad, err)
		}
	}
}

// #4849: each adapter names its own field and example with the one shared
// check; the rule is the same whatever the words.
func TestCheckPublicURLAsNamesTheField(t *testing.T) {
	t.Parallel()
	w := URLWords{Address: "the URL", Example: "https://example.com/start", Sentence: true}
	for raw, want := range map[string]string{
		"https://127.0.0.1/x":      "The URL points to a private or local address (127.0.0.1); give a public address, or ask whoever runs this Mergepace server to allow it.",
		"https://localhost/x":      "The URL points to this computer (localhost); give a public address, or ask whoever runs this Mergepace server to allow it.",
		"http://example.com/x":     "Give the full https:// address, e.g. https://example.com/start.",
		"https:///x":               "The URL has no host name; give the full https:// address, e.g. https://example.com/start.",
		"https://u:p@example.com/": "Take the user name and password out of the URL, so it reads like https://example.com/start.",
		"https://example.com/#x":   "Take the #part off the end of the URL; it is never sent.",
		"https://example.com/a b":  "The URL contains a space, line break or other invisible character; paste it again on one line.",
	} {
		if err := CheckPublicURLAs(raw, w); err == nil || err.Error() != want {
			t.Errorf("CheckPublicURLAs(%q) = %v, want %q", raw, err, want)
		}
		if err := CheckPublicURL(raw); err == nil {
			t.Errorf("CheckPublicURL(%q) accepted what CheckPublicURLAs refuses", raw)
		}
	}
	// The default words: a clause for a caller to wrap.
	const want = "the address points to a private or local address (10.0.0.1); give a public one, or ask whoever runs this Mergepace server to allow it"
	if err := CheckPublicURL("https://10.0.0.1/"); err == nil || err.Error() != want {
		t.Errorf("CheckPublicURL(10.0.0.1) = %v, want %q", err, want)
	}
	if err := CheckPublicURLAs("https://example.com/", w); err != nil {
		t.Errorf("a public address is refused: %v", err)
	}
}
