// Package plaintext tells plain text from text that hides or reorders
// what a person sees: control characters, format characters (zero-width
// and direction marks), line and paragraph separators and the invisible
// fillers that draw nothing. Every check of names, labels, addresses and
// other short text people type uses it, so there is one list to keep up
// to date. It imports nothing of Mergepace's, so any package can use it.
package plaintext

import "unicode"

// invisibleFillers are characters that draw nothing but aren't format
// characters, so the Unicode categories alone let them through.
var invisibleFillers = map[rune]bool{
	0x115F: true, // Hangul choseong filler
	0x1160: true, // Hangul jungseong filler
	0x17B4: true, // Khmer vowel inherent aq
	0x17B5: true, // Khmer vowel inherent aa
	0x2800: true, // braille pattern blank
	0x3164: true, // Hangul filler
	0xFFA0: true, // halfwidth Hangul filler
}

// Hidden reports whether r is a character Plain refuses: a control
// character, a format character, a line or paragraph separator or one of
// the invisible fillers.
func Hidden(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || invisibleFillers[r]
}

// Plain reports whether s has no Hidden character. Accents, spaces and
// emoji pass. An empty string is plain; callers check for empty
// themselves.
func Plain(s string) bool {
	for _, r := range s {
		if Hidden(r) {
			return false
		}
	}
	return true
}

// Label reports whether s is plain (Plain) apart from the joiner that
// joined emoji use (U+200D, as in 👩‍💻): the check for labels, branch
// prefixes and other one-line names people type, so a label that saves on
// the Settings page loads from .mergepace.yml too (#2017).
func Label(s string) bool {
	for _, r := range s {
		if r != '\u200d' && Hidden(r) {
			return false
		}
	}
	return true
}
