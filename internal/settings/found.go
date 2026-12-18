package settings

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/match"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// Found entries joined into the lists in force (docs/design/ui/README.md,
// "Lists found in each repository", build step 3): the risky entries found
// in a repository's own files are added to its risky-files list in force,
// minus the ones the repository turned off (RiskyFoundOff), and the
// generated ones to its generated files. They only ever add.

// MaxRiskyFoundOff is the most found entries a repository can turn off: as
// many as can be found.
const MaxRiskyFoundOff = match.MaxFound

// Unknown is the risky pattern in force while the found entries can't be
// known (codehost.FoundNow.CantLoad: the saved ones may hold more than this
// copy read): every file counts as risky, the strictest (fail closed).
const Unknown = "**"

// JoinFound is cfg, the settings in force for a repository, with f, its found
// entries, joined in:
//   - risky entries go into the merge rules' risky-files list in force
//     (mergerule.Policy.WithFound), except those off names (RiskyFoundOff,
//     ignoring case). A list off that can't be read (ValidFoundOff) turns
//     nothing off;
//   - generated entries are added to cfg.Generated (stats and replay);
//   - while the saved entries can't be read (f.CantLoad), every file counts
//     as risky (Unknown): they may hold any entry, and none of them may be
//     dropped. Like every found entry, it never makes a decision looser
//     (WithFound leaves a "Risky files" line looser than "Anything else"
//     alone).
//
// With nothing found or saved yet cfg is as it was: the lists in force alone.
// cfg's lists are copied, never changed.
func JoinFound(cfg config.Config, f codehost.FoundNow, off []string) config.Config {
	if !ValidFoundOff(off) {
		off = nil // can't be read: nothing turned off
	}
	var risky []string
	for _, e := range f.Lists.Risky {
		if !turnedOff(e.Pattern, off) {
			risky = append(risky, e.Pattern)
		}
	}
	if f.CantLoad {
		risky = append(risky, Unknown)
	}
	cfg.Merge = cfg.Merge.WithFound(risky)
	gen := slices.Clone(cfg.Generated)
	for _, e := range f.Lists.Generated {
		if !slices.Contains(gen, e.Pattern) {
			gen = append(gen, e.Pattern)
		}
	}
	cfg.Generated = gen
	return cfg
}

// ValidFoundOff reports whether off can be read as a RiskyFoundOff list: at
// most MaxRiskyFoundOff entries, each one BadFoundOff accepts.
func ValidFoundOff(off []string) bool {
	if len(off) > MaxRiskyFoundOff {
		return false
	}
	for _, o := range off {
		if BadFoundOff(o) != "" {
			return false
		}
	}
	return true
}

// turnedOff reports whether off names pattern, ignoring case.
func turnedOff(pattern string, off []string) bool {
	for _, o := range off {
		if strings.EqualFold(strings.TrimSpace(o), pattern) {
			return true
		}
	}
	return false
}

// BadFoundOff says what is wrong with p as an entry of RiskyFoundOff, or ""
// when it can be used: one file pattern of at most mergerule.MaxPattern
// characters, without spaces, commas or hidden characters, that isn't
// Unknown (it is never a found entry).
func BadFoundOff(p string) string {
	p = strings.TrimSpace(p)
	switch {
	case p == "" || strings.ContainsAny(p, " ,\t\r\n"):
		return "Write one file pattern at a time, without spaces or commas."
	case len(p) > mergerule.MaxPattern || !utf8.ValidString(p):
		return fmt.Sprintf("A pattern can be at most %d characters. Shorten the one starting %q.", mergerule.MaxPattern, clip(p))
	case strings.IndexFunc(p, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0:
		return fmt.Sprintf("Remove the hidden characters from the pattern starting %q.", clip(p))
	case p == Unknown:
		return fmt.Sprintf("%q is never a found entry, so it can't be turned off.", Unknown)
	}
	return ""
}

// validateFoundOff checks RiskyFoundOff before it is saved.
func validateFoundOff(list []string) error {
	if len(list) > MaxRiskyFoundOff {
		return fmt.Errorf("At most %d found files can be turned off. Remove some, then save.", MaxRiskyFoundOff)
	}
	for i, p := range list {
		if msg := BadFoundOff(p); msg != "" {
			return fmt.Errorf("%s", msg)
		}
		for _, q := range list[:i] {
			if strings.EqualFold(p, q) {
				return fmt.Errorf("The pattern %q is turned off twice. Remove one, then save.", clip(p))
			}
		}
	}
	return nil
}
