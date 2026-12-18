package integration

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// URLWords says how CheckPublicURLAs's errors name the address, so each
// adapter's message names its own field with the one shared check.
type URLWords struct {
	// Address is what the errors call the address, e.g. "the URL" or "the
	// GitLab address". Empty is "the address".
	Address string
	// Example is the address the errors give as an example. Empty is
	// https://example.com/.
	Example string
	// Sentence makes each error a sentence: a capital letter first and a
	// full stop at the end. Off, the error is a clause for a caller to wrap.
	Sentence bool
}

// CheckPublicURL checks an https:// address a person typed in (an
// OptionURL's Validate) with the default words; see CheckPublicURLAs.
func CheckPublicURL(raw string) error { return CheckPublicURLAs(raw, URLWords{}) }

// CheckPublicURLAs checks an https:// address a person typed in: one line
// with no spaces, a host, no user name, password or #part, and, as the
// calls through safehttp require, a public IP address or a host name: a
// private or local IP address, or localhost, only when the server's
// operator allows it (outbound.allow). The error says what to fix in plain
// words, naming the address as w says, and never repeats the address.
func CheckPublicURLAs(raw string, w URLWords) error {
	if err := checkPublicURL(raw, w); err != nil {
		if !w.Sentence {
			return err
		}
		m := err.Error()
		r, n := utf8.DecodeRuneInString(m)
		return errors.New(string(unicode.ToUpper(r)) + m[n:] + ".")
	}
	return nil
}

func checkPublicURL(raw string, w URLWords) error {
	addr, example := w.Address, w.Example
	if addr == "" {
		addr = "the address"
	}
	if example == "" {
		example = "https://example.com/"
	}
	// "the address points to … address; give a public one", but "the URL
	// points to … address; give a public address".
	public := "a public address"
	if strings.HasSuffix(addr, "address") {
		public = "a public one"
	}
	if strings.IndexFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) }) >= 0 || strings.ContainsAny(raw, " ") {
		return fmt.Errorf("%s contains a space, line break or other invisible character; paste it again on one line", addr)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Opaque != "" {
		return fmt.Errorf("give the full https:// address, e.g. %s", example)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("%s has no host name; give the full https:// address, e.g. %s", addr, example)
	}
	if u.User != nil {
		return fmt.Errorf("take the user name and password out of %s, so it reads like %s", addr, example)
	}
	if u.Fragment != "" || strings.Contains(raw, "#") {
		return fmt.Errorf("take the #part off the end of %s; it is never sent", addr)
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if !safehttp.Allowed(host, a) {
			return fmt.Errorf("%s points to a private or local address (%s); give %s, or ask whoever runs this Mergepace server to allow it", addr, a.Unmap(), public)
		}
		return nil
	}
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if (h == "localhost" || strings.HasSuffix(h, ".localhost")) && !safehttp.AllowedName(h) {
		return fmt.Errorf("%s points to this computer (localhost); give %s, or ask whoever runs this Mergepace server to allow it", addr, public)
	}
	return nil
}
