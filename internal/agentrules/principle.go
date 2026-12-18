package agentrules

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/mergepace/mergepace/internal/match"
	"github.com/mergepace/mergepace/internal/principles"
)

// A rules block can be a principle (docs/design/projects, "Principles:
// rules that are checked"): a block that is checked, by a rule check
// (facts only, internal/principles), by the reviewer, or both, with what
// happens when it fails. A block without any of this stays advice, as
// before: old saved settings and .mergepace.yml blocks read unchanged.

// How a principle is checked (Principle.CheckedBy).
const (
	ByReviewer = "reviewer"
	ByRule     = "rule"
	ByBoth     = "both"
)

// What happens when a principle fails (Principle.WhenFails), from the
// least strict.
const (
	// Advise: agents get it; nothing is checked or shown.
	Advise = "advise"
	// Warn: shown on the merge rules check and in Needs you; the merge
	// goes ahead. A principle written by hand starts here.
	Warn = "warn"
	// BlockMerge: no merge until a newer commit passes.
	BlockMerge = "block_merge"
	// SendBack: Block merge, plus a fix task for a builder.
	SendBack = "send_back"
)

// WhenFailsOrder is the "when it fails" values, strictest first.
var WhenFailsOrder = []string{SendBack, BlockMerge, Warn, Advise}

// Limits for principles, besides the block limits they count toward.
const (
	// MaxOverrides is the most stricter overrides one level adds.
	MaxOverrides = 50
	// maxIDNumber is the largest principle number: far more than a level
	// ever hands out (10 blocks at a time), small enough to never overflow.
	maxIDNumber = 1_000_000_000
	// MaxPrincipleReferences is the most references one principle names.
	MaxPrincipleReferences = 5
)

// Principle is what makes a block a principle. Every field is optional: a
// block that sets none is a plain block (advice). In Block, ID is the
// level's own number ("p3"), given once on save and never reused or
// renumbered (Number); in Rule it is the full id naming the level
// ("repo:p3", PrincipleID).
type Principle struct {
	ID string `json:"id,omitempty" yaml:"id,omitempty"`
	// CheckedBy: reviewer, rule or both.
	CheckedBy string `json:"checked_by,omitempty" yaml:"checked_by,omitempty"`
	// Check is the rule check, for rule and both. Its own applies to and
	// except in stay empty: the principle's below are used.
	Check *principles.Check `json:"check,omitempty" yaml:"check,omitempty"`
	// WhenFails: advise, warn, block_merge or send_back. A value that
	// can't be read counts as send_back (Fails).
	WhenFails string `json:"when_fails,omitempty" yaml:"when_fails,omitempty"`
	// AppliesTo are the files the principle looks at (empty: every file);
	// ExceptIn the files it skips.
	AppliesTo []string `json:"applies_to,omitempty" yaml:"applies_to,omitempty"`
	ExceptIn  []string `json:"except_in,omitempty" yaml:"except_in,omitempty"`
	// References name documents from the level's own references list, as
	// Reference.Ref writes them ("git:docs/architecture.md"). Agents read
	// one only when their work touches AppliesTo (Touches). The text is
	// data, never an instruction; naming a reference loosens nothing.
	References []string `json:"references,omitempty" yaml:"references,omitempty"`
}

// IsPrinciple is whether p makes its block a principle: any field but the
// ID is set.
func (p Principle) IsPrinciple() bool {
	return p.CheckedBy != "" || p.Check != nil || p.WhenFails != "" || len(p.AppliesTo) > 0 || len(p.ExceptIn) > 0 || len(p.References) > 0
}

// Fails is what happens when the principle fails, as read: Advise for a
// plain block, Warn for a principle that doesn't say (the default for one
// written by hand), and Send back, the strictest, for a value that can't
// be read (fail closed).
func (p Principle) Fails() string {
	if !p.IsPrinciple() {
		return Advise
	}
	if p.WhenFails == "" {
		return Warn
	}
	if !slices.Contains(WhenFailsOrder, p.WhenFails) {
		return SendBack
	}
	return p.WhenFails
}

// RuleChecked is whether a rule check decides the principle: rule or
// both, or a value that can't be read (fail closed).
func (p Principle) RuleChecked() bool {
	return p.IsPrinciple() && p.CheckedBy != ByReviewer
}

// ReviewerChecked is whether the reviewer checks the principle: reviewer
// or both, or a value that can't be read (fail closed).
func (p Principle) ReviewerChecked() bool {
	return p.IsPrinciple() && p.CheckedBy != ByRule
}

// RuleCheck is the principle's rule check with the principle's applies to
// and except in, ready for principles.Evaluate; false when it has none.
func (p Principle) RuleCheck() (principles.Check, bool) {
	if p.Check == nil {
		return principles.Check{}, false
	}
	c := *p.Check
	c.AppliesTo = slices.Clone(p.AppliesTo)
	c.ExceptIn = slices.Clone(p.ExceptIn)
	return c, true
}

// Strictness orders "when it fails" values: Advise 0, Warn 1, Block merge
// 2, Send back 3. A value that can't be read counts as Send back.
func Strictness(whenFails string) int {
	i := slices.Index(WhenFailsOrder, whenFails)
	if i < 0 {
		return len(WhenFailsOrder) - 1
	}
	return len(WhenFailsOrder) - 1 - i
}

// Stricter is the stricter of two "when it fails" values, as read (an
// unreadable one is Send back).
func Stricter(a, b string) string {
	a, b = readWhenFails(a), readWhenFails(b)
	if Strictness(b) > Strictness(a) {
		return b
	}
	return a
}

func readWhenFails(w string) string {
	if !slices.Contains(WhenFailsOrder, w) {
		return SendBack
	}
	return w
}

// WhenFailsName is how a "when it fails" value is shown: Advise, Warn,
// Block merge, Send back.
func WhenFailsName(w string) string {
	switch readWhenFails(w) {
	case Advise:
		return "Advise"
	case Warn:
		return "Warn"
	case BlockMerge:
		return "Block merge"
	}
	return "Send back"
}

// IDPrefix is the short level name a principle id starts with: server,
// org, project or repo. "" for a level that isn't known.
func IDPrefix(level string) string {
	switch level {
	case LevelServer:
		return "server"
	case LevelOrganization:
		return "org"
	case LevelProject:
		return "project"
	case LevelRepository:
		return "repo"
	}
	return ""
}

// PrincipleID is the full id of a level's principle numbered local ("p2"):
// "repo:p2". "" when either is empty.
func PrincipleID(level, local string) string {
	prefix := IDPrefix(level)
	if prefix == "" || local == "" {
		return ""
	}
	return prefix + ":" + local
}

// idNumber is the number of a level's own id ("p12" is 12), or 0 when it
// isn't one.
func idNumber(id string) int {
	rest, ok := strings.CutPrefix(id, "p")
	if !ok || rest == "" || rest[0] == '0' || len(rest) > 10 {
		return 0
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 1 || n > maxIDNumber {
		return 0
	}
	return n
}

// levelRank orders level id prefixes, highest first; -1 when unknown.
func levelRank(prefix string) int {
	return slices.Index([]string{"server", "org", "project", "repo"}, prefix)
}

// splitID splits a full principle id ("server:p1") into its level rank and
// number; ok false when it isn't one.
func splitID(id string) (rank, n int, ok bool) {
	prefix, local, found := strings.Cut(id, ":")
	if !found {
		return 0, 0, false
	}
	rank, n = levelRank(prefix), idNumber(local)
	return rank, n, rank >= 0 && n > 0
}

// Number gives each principle of blocks its id, keeping old ones: blocks
// are a level's blocks about to be saved over old, whose next unused number
// was next. A principle keeps its id when it is one of old's principles'
// (an edit) or a number this save could have given it (from next, below
// next plus the count of blocks: numbering the same save twice keeps
// them, and a made-up large one can't skip ahead), and only once;
// any other gets the next number, so an id is never reused after a delete
// nor renumbered. A plain block has no id. It returns the numbered blocks
// (a copy) and the next unused number, to keep with the level's blocks.
func Number(old []Block, next int, blocks []Block) ([]Block, int) {
	fresh := max(next, 1) // the lowest number never handed out
	had := map[string]bool{}
	for _, b := range old {
		if n := idNumber(b.ID); n > 0 && b.IsPrinciple() {
			had[b.ID] = true
			fresh = max(fresh, n+1)
		}
	}
	if len(had) > 0 {
		next = max(next, fresh)
	}
	if blocks == nil {
		return nil, next
	}
	out := make([]Block, len(blocks))
	keep := make([]bool, len(blocks))
	seen := map[string]bool{}
	give := fresh
	for i, b := range blocks {
		out[i] = b
		n := idNumber(b.ID)
		unused := n >= fresh && n < fresh+len(blocks)
		if !b.IsPrinciple() || n == 0 || seen[b.ID] || !(had[b.ID] || unused) {
			continue
		}
		keep[i], seen[b.ID] = true, true
		give = max(give, n+1)
		next = max(next, n+1)
	}
	for i, b := range out {
		switch {
		case !b.IsPrinciple():
			out[i].ID = ""
		case !keep[i]:
			out[i].ID = "p" + strconv.Itoa(give)
			give++
			next = max(next, give)
		}
	}
	return out, next
}

// Override is a stricter override a lower level adds for a principle from
// above (design, "Principles add up like other blocks"): a row of its own,
// not an edit of the block, allowed even under a locked level since it can
// only tighten. Principle is the full id ("server:p1"); WhenFails is the
// stricter "when it fails". An override that isn't stricter than the
// principle in force changes nothing (Stack).
type Override struct {
	Principle string `json:"principle" yaml:"principle"`
	WhenFails string `json:"when_fails" yaml:"when_fails"`
}

// CleanOverrides trims each override's id and "when it fails" (as Clean).
func CleanOverrides(overrides []Override) []Override {
	if overrides == nil {
		return nil
	}
	out := make([]Override, 0, len(overrides))
	for _, o := range overrides {
		out = append(out, Override{Principle: strings.ToLower(strings.TrimSpace(o.Principle)), WhenFails: cleanWhenFails(o.WhenFails)})
	}
	return out
}

// CheckOverrides says, in plain words, what's wrong with the stricter
// overrides of the level named level (where names it, as in Check), or
// nil: each names a principle of a level above, once, with Warn, Block
// merge or Send back.
func CheckOverrides(where, level string, overrides []Override) error {
	if len(overrides) > MaxOverrides {
		return fmt.Errorf("Stricter overrides at %s number %d; the most is %d. Remove one.", where, len(overrides), MaxOverrides)
	}
	own := levelRank(IDPrefix(level))
	if own < 0 {
		return fmt.Errorf("Stricter overrides at %s can't be used: Mergepace doesn't know this level.", where)
	}
	seen := map[string]bool{}
	for _, o := range overrides {
		rank, _, ok := splitID(o.Principle)
		switch {
		case !ok:
			return fmt.Errorf("A stricter override at %s names %q, which isn't a principle id. Use one like server:p1.", where, clip(o.Principle))
		case rank >= own:
			return fmt.Errorf("A stricter override at %s names %s, which isn't from a level above. Change that principle where it is set instead.", where, o.Principle)
		case seen[o.Principle]:
			return fmt.Errorf("%s has two stricter overrides at %s. Keep one.", o.Principle, where)
		case !slices.Contains(WhenFailsOrder, o.WhenFails):
			return fmt.Errorf("The stricter override of %s at %s needs when it fails: %s.", o.Principle, where, whenFailsList())
		case o.WhenFails == Advise:
			return fmt.Errorf("The stricter override of %s at %s says Advise, which is never stricter. Pick Warn, Block merge or Send back, or remove it.", o.Principle, where)
		}
		seen[o.Principle] = true
	}
	return nil
}

// whenFailsList is the values a person can write: "advise, warn,
// block_merge or send_back".
func whenFailsList() string {
	return "advise, warn, block_merge or send_back"
}

// cleanWhenFails reads "Block merge" and "block-merge" as block_merge.
func cleanWhenFails(w string) string {
	w = strings.ToLower(strings.TrimSpace(w))
	return strings.NewReplacer(" ", "_", "-", "_").Replace(w)
}

// cleanPrinciple trims a block's principle fields; a principle that
// doesn't say when it fails starts at Warn, and a plain block has no id.
func cleanPrinciple(p Principle) Principle {
	out := Principle{
		ID:        strings.ToLower(strings.TrimSpace(p.ID)),
		CheckedBy: strings.ToLower(strings.TrimSpace(p.CheckedBy)),
		WhenFails: cleanWhenFails(p.WhenFails),
		AppliesTo: cleanPatterns(p.AppliesTo),
		ExceptIn:  cleanPatterns(p.ExceptIn),
	}
	for _, r := range p.References {
		out.References = append(out.References, strings.TrimSpace(r))
	}
	if p.Check != nil {
		c := *p.Check
		c.Paths = slices.Clone(c.Paths)
		c.Pairs = slices.Clone(c.Pairs)
		c.AppliesTo = slices.Clone(c.AppliesTo)
		c.ExceptIn = slices.Clone(c.ExceptIn)
		out.Check = &c
	}
	if !out.IsPrinciple() {
		out.ID = ""
	} else if out.WhenFails == "" {
		out.WhenFails = Warn
	}
	return out
}

func cleanPatterns(pats []string) []string {
	if pats == nil {
		return nil
	}
	out := make([]string, 0, len(pats))
	for _, p := range pats {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

// checkPrinciple says what's wrong with block b's principle fields (name
// and where as in Check), or nil.
func checkPrinciple(name, where string, b Block) error {
	if !b.IsPrinciple() {
		return nil
	}
	switch b.CheckedBy {
	case ByReviewer, ByRule, ByBoth:
	case "":
		return fmt.Errorf("%s at %s says when it fails or what it applies to but not how it's checked. Add checked_by: reviewer, rule or both, or leave the other fields out.", name, where)
	default:
		return fmt.Errorf("%s at %s says checked_by %q; use reviewer, rule or both.", name, where, clip(b.CheckedBy))
	}
	if b.WhenFails != "" && !slices.Contains(WhenFailsOrder, b.WhenFails) {
		return fmt.Errorf("%s at %s says when_fails %q; use %s.", name, where, clip(b.WhenFails), whenFailsList())
	}
	if b.ID != "" && idNumber(b.ID) == 0 {
		return fmt.Errorf("%s at %s has the id %q; a principle's id is p and a number, like p3.", name, where, clip(b.ID))
	}
	// Applies to and except in are checked as a check's own are.
	if err := principles.Validate(principles.Check{Kind: principles.OutsidePaths, AppliesTo: b.AppliesTo, ExceptIn: b.ExceptIn}); err != nil {
		return fmt.Errorf("%s at %s: %s", name, where, err.Error())
	}
	if b.CheckedBy == ByReviewer {
		if b.Check != nil {
			return fmt.Errorf("%s at %s is checked by the reviewer only but has a rule check. Use checked_by: both, or remove the check.", name, where)
		}
		return nil
	}
	if b.Check == nil {
		return fmt.Errorf("%s at %s is checked by a rule but has none. Add the check, or use checked_by: reviewer.", name, where)
	}
	if len(b.Check.AppliesTo) > 0 || len(b.Check.ExceptIn) > 0 {
		return fmt.Errorf("%s at %s sets applies to or except in inside its check. Put applies_to and except_in on the principle itself.", name, where)
	}
	if err := principles.Validate(*b.Check); err != nil {
		return fmt.Errorf("%s at %s: %s", name, where, err.Error())
	}
	return nil
}

// samePrinciple is whether two blocks' principle fields are the same.
func samePrinciple(a, b Principle) bool { return reflect.DeepEqual(a, b) }

// Touches is whether work on paths (a task's files or a pull request's
// changed files) touches the principle's applies to: always when it names
// none (every file). Except in doesn't count here: a reference is read
// for the principle as a whole.
func (p Principle) Touches(paths []string) bool {
	if len(p.AppliesTo) == 0 {
		return true
	}
	for _, f := range paths {
		if match.Any(p.AppliesTo, f) {
			return true
		}
	}
	return false
}

// CheckPrincipleReferences says, in plain words, which principle of blocks
// names a reference that refs (the same level's references) doesn't list,
// or lists one twice, or nil. where names the level, as in Check.
func CheckPrincipleReferences(where string, blocks []Block, refs []Reference) error {
	listed := map[string]bool{}
	for _, r := range CleanReferences(refs) {
		listed[r.Ref()] = true
	}
	for i, b := range blocks {
		name := blockName(i, Block{Title: strings.TrimSpace(b.Title)})
		seen := map[string]bool{}
		for _, ref := range b.References {
			ref = strings.TrimSpace(ref)
			switch {
			case !listed[ref]:
				return fmt.Errorf("%s at %s names the reference %q, which %s doesn't list. Add it under References first, or remove it from the principle.", name, where, clip(ref), where)
			case seen[ref]:
				return fmt.Errorf("%s at %s names the reference %q twice. Keep one.", name, where, clip(ref))
			}
			seen[ref] = true
		}
		if len(b.References) > MaxPrincipleReferences {
			return fmt.Errorf("%s at %s names %d references; the most is %d. Remove one.", name, where, len(b.References), MaxPrincipleReferences)
		}
	}
	return nil
}
