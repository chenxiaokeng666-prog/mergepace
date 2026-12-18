package i18n

import (
	"regexp"
	"testing"
)

func TestPick(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, accept, saved string
		want                Lang
	}{
		{"empty", "", "", "en"},
		{"french", "fr", "", "fr"},
		{"region", "fr-CA", "", "fr"},
		{"case", "FR-ca", "", "fr"},
		{"quality order", "en;q=0.5, fr;q=0.9", "", "fr"},
		{"quality english wins", "fr;q=0.2, en;q=0.8", "", "en"},
		{"skips unknown", "de, es;q=0.9, fr;q=0.5", "", "fr"},
		{"unknown", "de, ja", "", "en"},
		{"star", "*", "", "en"},
		{"garbage", ";;;,q=,=;", "", "en"},
		{"bad q ignored", "fr;q=abc, en", "", "en"},
		{"q zero not wanted", "fr;q=0, en", "", "en"},
		{"saved wins", "en", "fr", "fr"},
		{"saved unknown falls to header", "fr", "xx", "fr"},
		{"saved region", "en", "fr-CA", "fr"},
	}
	for _, c := range cases {
		if got := Pick(c.accept, c.saved); got != c.want {
			t.Errorf("%s: Pick(%q,%q) = %q, want %q", c.name, c.accept, c.saved, got, c.want)
		}
	}
}

func TestText(t *testing.T) {
	t.Parallel()
	if got := Text("fr", "i18n.sample.greeting", map[string]string{"name": "Ana"}); got != "Bonjour, Ana" {
		t.Errorf("fr greeting = %q", got)
	}
	if got := Text("en", "i18n.sample.greeting", map[string]string{"name": "Ana"}); got != "Hello, Ana" {
		t.Errorf("en greeting = %q", got)
	}
	cat := map[Lang]map[string]string{"en": {"a": "English {x}"}, "fr": {}}
	if got := textIn(cat, "fr", "a", map[string]string{"x": "1"}); got != "English 1" {
		t.Errorf("fallback = %q", got)
	}
	if got := textIn(cat, "xx", "a", nil); got != "English {x}" {
		t.Errorf("unknown lang = %q", got)
	}
	if got := Text("en", "no.such.key", nil); got != "" {
		t.Errorf("missing key = %q, want empty", got)
	}
}

func TestPlurals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		lang Lang
		n    string
		want string
	}{
		{"en", "0", "0 tasks taken"},
		{"en", "1", "1 task taken"},
		{"en", "2", "2 tasks taken"},
		{"fr", "0", "0 tâche prise"},
		{"fr", "1", "1 tâche prise"},
		{"fr", "2", "2 tâches prises"},
		{"fr", "x", ""}, // not a number: no plural form, no base key
	}
	for _, c := range cases {
		if got := Text(c.lang, "i18n.sample.tasks", map[string]string{"n": c.n}); got != c.want {
			t.Errorf("%s n=%s: %q, want %q", c.lang, c.n, got, c.want)
		}
	}
}

var placeholder = regexp.MustCompile(`\{[a-z_]+\}`)

func placeholders(s string) map[string]bool {
	out := map[string]bool{}
	for _, p := range placeholder.FindAllString(s, -1) {
		out[p] = true
	}
	return out
}

// TestMessageFiles fails when a language file misses a key en.json has, has
// a key en.json doesn't, or uses a placeholder en.json doesn't (or drops one).
func TestMessageFiles(t *testing.T) {
	t.Parallel()
	cat := load()
	en := cat[English]
	if len(en) == 0 {
		t.Fatal("en.json is empty")
	}
	for lang, m := range cat {
		if lang == English {
			continue
		}
		for k, v := range m {
			base, ok := en[k]
			if !ok {
				t.Errorf("%s: key %q is not in en.json", lang, k)
				continue
			}
			want, got := placeholders(base), placeholders(v)
			for p := range got {
				if !want[p] {
					t.Errorf("%s: %q uses %s, which en.json doesn't", lang, k, p)
				}
			}
			for p := range want {
				if !got[p] {
					t.Errorf("%s: %q is missing %s", lang, k, p)
				}
			}
		}
	}
}

// Every language file must have every key en.json has.
func TestMessageFilesComplete(t *testing.T) {
	t.Parallel()
	cat := load()
	for lang, m := range cat {
		if lang == English {
			continue
		}
		for k := range cat[English] {
			if _, ok := m[k]; !ok {
				t.Errorf("%s: missing key %q", lang, k)
			}
		}
	}
}

func TestLanguages(t *testing.T) {
	t.Parallel()
	ls := Languages()
	if len(ls) < 2 || ls[0] != English || ls[1] != "fr" {
		t.Errorf("Languages() = %v", ls)
	}
}
