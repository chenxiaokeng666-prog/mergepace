package route

import "testing"

func TestPlainText(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "fix login", "#42", "café déjà vu", "Ünïcode 日本語", "ship it 🚀", "a-b_c/d"} {
		if !PlainText(s) {
			t.Errorf("PlainText(%q) = false, want true", s)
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
	} {
		if PlainText(s) {
			t.Errorf("%s: PlainText(%q) = true, want false", name, s)
		}
	}
}
