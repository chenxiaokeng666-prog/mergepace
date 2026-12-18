package settings

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/plaintext"
	"github.com/mergepace/mergepace/internal/wording"
)

// planLabels is the plan label and the labels it must differ from, as in
// force: the question label first, then the task, urgent, strong and
// light labels.
type planLabels struct {
	plan   string
	others [5]string
}

// labelsOf is st's labels in force once put over base.
func labelsOf(st Settings, base config.Config) planLabels {
	t := st.Apply(base).Tasks
	return planLabels{t.PlanLabel, [5]string{t.QuestionLabel, t.Label, t.UrgentLabel, t.StrongLabel, t.LightLabel}}
}

// planClash refuses a plan label named like the question, task, urgent,
// strong or light label in force once st is put over base. With prev (the
// row st replaces), a clash prev already had in force with both labels
// unchanged is kept.
func planClash(st Settings, prev *Settings, base config.Config) error {
	now := labelsOf(st, base)
	var was *planLabels
	if prev != nil {
		w := labelsOf(*prev, base)
		was = &w
	}
	if now.plan == "" {
		return nil
	}
	for i, l := range now.others {
		if l == "" || !strings.EqualFold(now.plan, l) {
			continue
		}
		if was != nil && strings.EqualFold(was.plan, now.plan) && strings.EqualFold(was.others[i], l) {
			continue // kept as it was
		}
		if i == 0 {
			return errors.New(questionPlanMsg)
		}
		return errors.New(planClashMsg)
	}
	return nil
}

// PlanLabelProblem checks only st's plan label, as saving st over prev
// with base would: its shape, a hidden character new since prev, and a
// clash with the other labels and the question label in force. A page
// that asks "Looser:" checks it first, so a plan label that won't save is
// never asked about, while the rest of the row (a saved value Mergepace
// still accepts) never stops the planner's lines being shown. Empty keeps
// the server's and is checked as that.
func (st Settings) PlanLabelProblem(prev Settings, base config.Config) error {
	if l := strings.TrimSpace(st.PlanLabel); l != "" {
		if config.BadQuestionLabel(l) {
			return fmt.Errorf("The plan label must be 1 to %d characters, without commas.", MaxLabel)
		}
		if l != strings.TrimSpace(prev.PlanLabel) && !plainText(l, false) {
			return fmt.Errorf(hiddenMsg, "The plan label")
		}
	}
	return planClash(st.Clean(), &prev, base)
}

// QuestionLabelProblem checks only st's question label, as saving st over
// prev with base would: its shape, a hidden character, and a clash with
// the other labels and the plan label in force (one prev already had,
// with both labels unchanged, is kept, as ValidateOver keeps it). A page
// that asks "Looser:" for a renamed question label checks it first, so a
// label that won't save is never asked about, while the rest of the row
// never stops the line being shown.
func (st Settings) QuestionLabelProblem(prev Settings, base config.Config) error {
	st = st.Clean()
	if l := st.QuestionLabel; l != "" {
		switch {
		case hasControl(l, false):
			return fmt.Errorf(hiddenMsg, "The question label")
		case badLabel(l) || config.BadQuestionLabel(l):
			return fmt.Errorf("The question label must be 1 to %d characters, without commas.", MaxLabel)
		case questionClash(l, st.Label, st.UrgentLabel, st.StrongLabel, st.LightLabel):
			return errors.New(questionClashMsg)
		}
	}
	t := st.Apply(base).Tasks
	if questionClash(t.QuestionLabel, t.Label, t.UrgentLabel, t.StrongLabel, t.LightLabel) {
		return errors.New(questionClashMsg)
	}
	if err := planClash(st, &prev, base); err != nil && err.Error() == questionPlanMsg {
		return err
	}
	return nil
}

// AboutPlanLabel says whether msg, a refusal shown on a page, is about the
// plan label (its shape, a hidden character, or a clash with another
// label), so the page shows the plan label's field with it even where the
// field is folded away.
func AboutPlanLabel(msg string) bool {
	return strings.Contains(msg, "The plan label") || strings.Contains(msg, questionPlanMsg)
}

// questionClashMsg refuses a question label named like another task label.
const questionClashMsg = "The question label must differ from the task, urgent, strong and light labels: an issue with it is never handed out."

// questionPlanMsg refuses a question label named like the plan label.
const questionPlanMsg = "The question and plan labels must differ: an issue with the question label is never handed out. Rename one, then save."

// planClashMsg refuses a plan label named like another task label (the
// question label's clash is questionClashMsg).
const planClashMsg = "The plan label must differ from the task, urgent, strong and light labels. Pick another name, then save."

// questionClash reports whether the question label q is named like one of
// the other labels (ignoring case); empty ones don't count.
func questionClash(q string, others ...string) bool {
	for _, o := range others {
		if o != "" && strings.EqualFold(o, q) {
			return true
		}
	}
	return false
}

// badPrefix reports a branch prefix that is empty, too long, has spaces or
// control characters, or starts with "/". Validate says a prefix with a
// character plainText refuses has one (hiddenMsg) before this message.
func badPrefix(p string) bool {
	return p == "" || utf8.RuneCountInString(p) > MaxAgentEntry || !utf8.ValidString(p) || hasControl(p, false) ||
		strings.HasPrefix(p, "/") || strings.IndexFunc(p, unicode.IsSpace) >= 0
}

// accountName reports whether a is an account name: letters, digits and
// dashes, optionally followed by "[bot]", at most MaxAgentEntry characters.
func accountName(a string) bool {
	if len(a) > MaxAgentEntry {
		return false
	}
	a = strings.TrimSuffix(a, "[bot]")
	if a == "" {
		return false
	}
	for _, r := range a {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// clip shortens s for an error message, so a long entry doesn't flood the
// page, and drops every character plaintext hides (control and format
// characters, line and paragraph separators, invisible fillers), so a
// quoted value can't hide or reorder text in the message.
var clip = func(s string) string {
	return wording.Shorten(strings.Map(func(r rune) rune {
		if plaintext.Hidden(r) {
			return -1
		}
		return r
	}, s), 40)
}

// badLabel reports a label name that is set but too long, has control
// characters or a comma.
func badLabel(l string) bool {
	return l != "" && (utf8.RuneCountInString(l) > MaxLabel || hasControl(l, false) || strings.Contains(l, ","))
}

// hasControl reports control and invisible formatting characters (which can
// hide or reorder text), allowing newlines and tabs when asked, and the
// joiner emoji use. It is the check settings read back must pass; what a
// save adds must also be plainText (NewHidden), so settings saved before
// that stricter check keep loading (#1964).
func hasControl(s string, newlines bool) bool {
	for _, r := range s {
		switch {
		case newlines && (r == '\n' || r == '\t'), r == '\u200d':
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r):
			return true
		}
	}
	return false
}

// hiddenFocus is the first focus label with a control or invisible
// formatting character (hasControl), or "" when none.
func hiddenFocus(focus []string) string {
	for _, l := range focus {
		if hasControl(l, false) {
			return l
		}
	}
	return ""
}

// plainText reports whether s has none of the characters plaintext.Label
// refuses (control and format characters but the joiner emoji use, line
// and paragraph separators, invisible fillers), allowing newlines and tabs
// when asked.
func plainText(s string, newlines bool) bool {
	if !newlines {
		return plaintext.Label(s)
	}
	return plaintext.Label(strings.NewReplacer("\n", "", "\t", "").Replace(s))
}

// hiddenMsg is what to tell someone whose label held an invisible or
// control character.
const hiddenMsg = "%s has an invisible or control character in it. Type it again, then save."

// hiddenInstructions is what to tell someone whose instructions held one.
const hiddenInstructions = "The instructions have an invisible or control character in them; only line breaks and tabs are kept. Paste them again as plain text, then save."

// NewHidden says, in words for the Settings page, which text of st holds
// an invisible or control character (plainText) that prev, what is saved
// now, doesn't hold there. Only new text is refused: text saved before
// this check was stricter keeps loading and saving as it is (#1964). With
// an empty prev every text of st is new. Saving checks it; a page that
// shows a confirmation checks it first, so a value that won't save is
// refused before anything is asked.
func (st Settings) NewHidden(prev Settings) error {
	for _, f := range []struct{ name, now, was string }{
		{"The task label", st.Label, prev.Label},
		{"The urgent label", st.UrgentLabel, prev.UrgentLabel},
		{"The strong label", st.StrongLabel, prev.StrongLabel},
		{"The light label", st.LightLabel, prev.LightLabel},
		{"The question label", st.QuestionLabel, prev.QuestionLabel},
		{"The plan label", st.PlanLabel, prev.PlanLabel},
	} {
		if f.now != f.was && !plainText(f.now, false) {
			return fmt.Errorf(hiddenMsg, f.name)
		}
	}
	for _, l := range st.Focus {
		if !plainText(l, false) && !slices.Contains(prev.Focus, l) {
			return fmt.Errorf(hiddenMsg, fmt.Sprintf("The focus label %q", clip(l)))
		}
	}
	for _, p := range st.AgentBranchPrefixes {
		if !plainText(p, false) && !slices.Contains(prev.AgentBranchPrefixes, p) {
			return fmt.Errorf(hiddenMsg, fmt.Sprintf("The branch prefix %q", clip(p)))
		}
	}
	if st.Instructions != prev.Instructions && !plainText(st.Instructions, true) {
		return errors.New(hiddenInstructions)
	}
	return nil
}

// ownPullSentence says task already has pull request number and to push to
// its branch, ending with end.
func ownPullSentence(task string, number int, branch, end string) string {
	to := "its branch"
	if branch != "" {
		to += " " + branch
	}
	return fmt.Sprintf("%s already has pull request #%d: push your changes to %s instead of opening a new one%s", task, number, to, end)
}

// IsIssue reports whether task names an issue: "#" and 1 to 9 digits, the
// form a pull request's "Fixes #12" refers to.
func IsIssue(task string) bool {
	if len(task) < 2 || len(task) > 10 || task[0] != '#' {
		return false
	}
	for _, c := range task[1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// TaskRef is task as Mergepace keeps it: a bare issue number ("81") is
// read as the issue ("#81"), so "81" and "#81" are one task. Anything else
// is kept as it is.
func TaskRef(task string) string {
	if IsIssue("#" + task) {
		return "#" + task
	}
	return task
}
