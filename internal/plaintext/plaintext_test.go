package plaintext

import "testing"

func TestPlain(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "fix login", "#42", "café déjà vu", "Ünïcode 日本語", "ship it 🚀", "a-b_c/d"} {
		if !Plain(s) {
			t.Errorf("Plain(%q) = false, want true", s)
		}
	}
	for name, s := range map[string]string{
		"newline":          "a\nb",
		"tab":              "a\tb",
		"nul":              "a\x00b",
		"del":              "a\x7fb",
		"zero width space": "a\u200bb",
		"joiner":           "a\u200db",
		"right-to-left":    "a\u202eb",
		"bom":              string(rune(0xFEFF)) + "a",
		"line separator":   "a\u2028b",
		"paragraph sep":    "a\u2029b",
		"hangul filler":    "a\u3164b",
		"choseong filler":  "a\u115fb",
		"jungseong filler": "a\u1160b",
		"halfwidth filler": "a\uffa0b",
		"braille blank":    "a\u2800b",
		"khmer inherent":   "a\u17b4b",
		"khmer inherent 2": "a\u17b5b",
	} {
		if Plain(s) {
			t.Errorf("%s: Plain(%q) = true, want false", name, s)
		}
	}
}

func TestLabel(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "needs-answer", "café", "ship it 🚀", "dev 👩\u200d💻", "a\u200db"} {
		if !Label(s) {
			t.Errorf("Label(%q) = false, want true", s)
		}
	}
	// Everything Plain refuses but the joiner, Label refuses too.
	for _, s := range []string{"a\nb", "a\tb", "a\x00b", "a\u200bb", "a\u202eb", "a\u2028b", "a\u2029b", "a\u3164b", "a\u2800b", "a\uffa0b", "\u200d\u200b"} {
		if Label(s) {
			t.Errorf("Label(%q) = true, want false", s)
		}
	}
}
