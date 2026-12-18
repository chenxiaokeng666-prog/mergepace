package mergerule

import (
	"fmt"
	"slices"
	"strings"
)

// Customize's "Before you save" (docs/design/ui/README.md, "Rules and
// settings without typing", "Customize: pick, don't type"): ChangesLines
// lists what changes between any two sets of lines, in Start again's
// sentences, so the page can show the "Looser:" lines before anything is
// saved.

// noTestsRank sorts the "Needs no tests" line above every other "Looser:"
// line: higher than any outcome's strictness (startagain.go).
const noTestsRank = 1 << 30

// ChangesLines compares the saved lines with the lines now on the page and
// lists in plain words, in this order: everything that gets looser
// ("Needs no tests" first, then strictest first), or "Nothing gets looser."; removed lines; moved lines
// (the tests line moved to the top first); added lines; lines whose
// conditions changed (unless a "Looser:" line already names the new
// conditions: each change is listed once); what gets stricter; and changes to the risky-files
// list. The lines, "Everything else" and the accounts trusted as reviewer
// agents (Policy.Reviewers, ReviewersChanges: an added account is among the
// "Looser:" lines, a removed one among the stricter), merge.agent_checks
// (AgentChecksChanges: turning it off is looser) and merge.needs_no_tests
// (NeedsNoTestsChanges: a pattern added is looser) are compared; review.* and
// the brake have their own (ReviewChanges, BrakeChanges).
//
// A saved line that goes is named in one "Looser:" sentence, with the
// loosest outcome its pull requests can now get from any line.
//
// It never misses a loosening: for every line of now, and for "Anything
// else", it works out the strictest outcome the saved lines could have
// given the pull requests that now reach it, and says "Looser" when the
// new outcome is looser than that. A pull request that reaches a line
// meets its conditions and none of the lines before it; the saved lines
// it can't meet (they contradict the line, or every pull request meeting
// them stops at an earlier line now) are left out, and the saved lines
// after one it surely meets can't decide it. When unsure (implies and
// contradicts only answer yes when sure), a saved line counts, so it leans
// towards "Looser". The same holds for the files that count as risky
// (Policy.RiskyPaths): a pattern no line lists any more is looser.
//
// dragged are the lines of now (indexes) the person moved, where the page
// knows it: when two lines swap places, the "Moved:" line names the one
// dragged rather than the other.
//
// When now doesn't pass Validate, ChangesLines returns nil and says
// nothing, not even "Nothing gets looser.": the page shows the lines'
// problems instead.
func ChangesLines(saved, now Policy, dragged ...int) []Change {
	return ChangesLinesFrom(saved, now, Origin{}, dragged...)
}

// Origin says where each side of a comparison comes from, in words like
// "project Client X" or "this server's settings", for a preview that
// compares the rules of two levels (a move or a transfer). Empty leaves
// the lines as ChangesLines writes them.
type Origin struct {
	// Was is where the saved lines (the rules before) come from, Now where
	// the lines now come from.
	Was, Now string
	// Reviewers is where now's trusted reviewer accounts (Policy.Reviewers)
	// come from, which can be a level other than Now's (the list is
	// inherited from above). Empty leaves the reviewer lines without a
	// level rather than naming a wrong one.
	Reviewers string
}

// was and now put " (from …)" after what comes from that side, when its
// origin is known.
func (o Origin) was(text string) string {
	if o.Was == "" {
		return text
	}
	return text + " (from " + o.Was + ")"
}

func (o Origin) now(text string) string {
	if o.Now == "" {
		return text
	}
	return text + " (from " + o.Now + ")"
}

// WithNow puts where the rules now come from into one of the comparison's
// sentences that ends in a full stop (a "Looser:" line about a setting the
// new side decides, such as ReviewChanges's), "…counts again (from
// organization fabrikam).". Empty Now leaves it as it is.
func (o Origin) WithNow(line string) string {
	if o.Now == "" || !strings.HasSuffix(line, ".") {
		return line
	}
	return strings.TrimSuffix(line, ".") + " (from " + o.Now + ")."
}

// ChangesLinesFrom is ChangesLines with each "Looser:" line saying where
// the rules it compares come from (Origin): every outcome, line and list a
// sentence names is followed by "(from …)" for the side it belongs to.
func ChangesLinesFrom(saved, now Policy, o Origin, dragged ...int) []Change {
	if now.Validate() != nil {
		return nil
	}
	// RiskyMarker stands for the default list (Sensitive) here, so a line
	// that only goes from the marker to that list, or back, changes nothing.
	saved, now = saved.WithRiskyFiles(nil), now.WithRiskyFiles(nil)
	pair := pairLines(saved, now)
	keptSaved := map[int]int{} // saved line → the line of now it stands for
	for k, j := range pair {
		if j >= 0 {
			keptSaved[j] = k
		}
	}

	type looser struct {
		rank int
		text string
	}
	var loose []looser
	var removed, moved, added, changed, stricter, risky []Change
	// Removed saved lines a "Looser:" line names: each is named once, with
	// the loosest outcome its pull requests can now get.
	type goneLine struct {
		k        int // the line of now (len(now.Rules): "Everything else")
		was, out Outcome
	}
	gone := map[int]goneLine{}
	// named: the saved line (or -1) each line of now's sentence above
	// already names.
	named := map[int]int{}
	// condSaid: the lines of now whose new conditions a "Looser:" sentence
	// already names ("… now checks … (was …)"), so no "Changed:" line says
	// it again (#3041): each change is listed, and counted, once.
	condSaid := map[int]bool{}

	// Each line of now, then "Everything else" (k == len(now.Rules)).
	for k := 0; k <= len(now.Rules); k++ {
		c, out := Cond{}, now.Default.normalize()
		if k < len(now.Rules) {
			c, out = now.Rules[k].When, now.Rules[k].Then.normalize()
		}
		was, w, ok := strictestSaved(saved, now, k, c, out)
		if !ok || !looserThan(out, was) {
			continue
		}
		named[k] = w
		var text string
		j := -1
		if k < len(now.Rules) {
			j = pair[k]
		}
		switch {
		case k == len(now.Rules) && w < 0:
			text = fmt.Sprintf(`Looser: "Everything else" was %s, now %s.`, o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
		case k < len(now.Rules) && j < 0:
			text = fmt.Sprintf("Looser: new line %s; those pull requests got %s before.",
				o.now(fmt.Sprintf("%s (%s: %s)", lineLabel(now, k), condText(c), outcomeShort(out))), o.was(outcomeNoun(was)))
		case j >= 0 && j == w && sameCond(saved.Rules[j].When, c):
			text = fmt.Sprintf("Looser: %s was %s, now %s.", lineLabel(now, k), o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
		case j >= 0 && !sameCond(saved.Rules[j].When, c):
			condSaid[k] = true
			text = fmt.Sprintf("Looser: %s now checks %s (was %s); some of those pull requests got %s before, now %s.",
				lineLabel(now, k), condText(c), condText(saved.Rules[j].When), o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
		default:
			if _, kept := keptSaved[w]; w >= 0 && !kept {
				g, seen := gone[w]
				if !seen || looserThan(out, g.out) {
					g.k, g.out = k, out
				}
				if !seen || strictness(was) > strictness(g.was) {
					g.was = was
				}
				gone[w] = g
				continue
			}
			text = causeText(saved, now, o, keptSaved, condSaid, k, w, was, out)
		}
		loose = append(loose, looser{strictness(was), text})
	}
	// Every other saved line, and the saved "Everything else", that could
	// decide pull requests a line of now (or "Everything else") now decides
	// with a looser outcome gets its own "Looser:" line too (#3060): the
	// sentence above names only the strictest of them.
	for k := 0; k <= len(now.Rules); k++ {
		c, out := Cond{}, now.Default.normalize()
		if k < len(now.Rules) {
			c, out = now.Rules[k].When, now.Rules[k].Then.normalize()
		}
		cands, ok := savedCandidates(saved, now, k, c)
		if !ok {
			continue
		}
		for _, w := range cands {
			if n, ok := named[k]; ok && n == w {
				continue
			}
			was := saved.Default.normalize()
			if w >= 0 {
				was = saved.Rules[w].Then.normalize()
			}
			if !looserThan(out, was) {
				continue
			}
			if _, kept := keptSaved[w]; w >= 0 && !kept {
				g, seen := gone[w]
				if !seen || looserThan(out, g.out) {
					g.k, g.out = k, out
				}
				if !seen || strictness(was) > strictness(g.was) {
					g.was = was
				}
				gone[w] = g
				continue
			}
			var text string
			switch {
			case w < 0 && k == len(now.Rules):
				text = fmt.Sprintf(`Looser: "Everything else" was %s, now %s.`, o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
			case w < 0:
				text = fmt.Sprintf(`Looser: some pull requests "Everything else" decided (%s) now meet %s: %s.`,
					o.was(outcomeNoun(was)), lineLabel(now, k), o.now(outcomeShort(out)))
			case k < len(now.Rules) && keptSaved[w] == k:
				if j := pair[k]; j == w {
					// The same line, looser: said above when it was the
					// strictest; otherwise here.
					text = fmt.Sprintf("Looser: %s was %s, now %s.", lineLabel(now, k), o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
				}
			default:
				text = causeText(saved, now, o, keptSaved, condSaid, k, w, was, out)
			}
			if text != "" {
				loose = append(loose, looser{strictness(was), text})
			}
		}
	}

	// Saved lines that go: named once each.
	for i, r := range saved.Rules {
		if g, ok := gone[i]; ok {
			// The loosest outcome its pull requests can now get from any
			// line, new ones included, so the one sentence says the most.
			if reach := loosestReach(r.When, now, -1, g.was); looserThan(reach, g.out) {
				g.out = reach
			}
			loose = append(loose, looser{strictness(g.was), causeText(saved, now, o, keptSaved, condSaid, g.k, i, g.was, g.out)})
			continue
		}
		if _, kept := keptSaved[i]; kept {
			continue
		}
		removed = append(removed, Change{ChangeRemoved, fmt.Sprintf("Removed: %s (%s: %s).", savedLabel(saved, i), condText(r.When), outcomeShort(r.Then))})
	}

	// Moved lines: the tests line to the top first (or added there), then
	// each kept line whose place among the kept lines changed. A tests line
	// said above is left out of that order, so the line that was first
	// isn't called moved too.
	testsTop := len(now.Rules) > 0 && isTestsLine(now.Rules[0]) && !TestsLineFirst(saved)
	switch j := firstTestsLine(saved); {
	case testsTop && j > 0 && pair[0] == j:
		moved = append(moved, Change{ChangeMoved, `Moved: "Tests not passing" goes to the top, so failing tests block every pull request.`})
	case testsTop && pair[0] < 0:
		added = append(added, Change{ChangeAdded, `Added: "Tests not passing" goes at the top, so failing tests block every pull request.`})
	default:
		testsTop = false
	}
	var order []int // saved indexes of the kept lines, in now's order
	var draggedLine []bool
	for k, j := range pair {
		if j >= 0 && !(k == 0 && testsTop) {
			order = append(order, j)
			draggedLine = append(draggedLine, slices.Contains(dragged, k))
		}
	}
	stay := inOrder(order, draggedLine)
	for n, j := range order {
		k := keptSaved[j]
		if stay[n] {
			continue
		}
		moved = append(moved, Change{ChangeMoved, fmt.Sprintf("Moved: %s is now line %d (was line %d).", lineLabel(now, k), k+1, j+1)})
	}

	// New lines, changed conditions and stricter outcomes.
	for k, r := range now.Rules {
		j := pair[k]
		switch {
		case j < 0 && k == 0 && testsTop:
			// Said above, in Start again's words.
		case j < 0:
			added = append(added, Change{ChangeAdded, fmt.Sprintf("Added: %s (%s: %s).", lineLabel(now, k), condText(r.When), outcomeShort(r.Then))})
		case !sameCond(saved.Rules[j].When, r.When) && !condSaid[k]:
			changed = append(changed, Change{ChangeChanged, fmt.Sprintf("Changed: %s now checks %s (was %s).", lineLabel(now, k), condText(r.When), condText(saved.Rules[j].When))})
		}
		if j >= 0 {
			o, n := saved.Rules[j].Then.normalize(), r.Then.normalize()
			if stricterThan(n, o) {
				stricter = append(stricter, Change{ChangeStricter, fmt.Sprintf("Stricter: %s was %s, now %s.", lineLabel(now, k), outcomeNoun(o), outcomeNoun(n))})
			}
		}
	}
	if o, n := saved.Default.normalize(), now.Default.normalize(); stricterThan(n, o) {
		stricter = append(stricter, Change{ChangeStricter, fmt.Sprintf(`Stricter: "Everything else" was %s, now %s.`, outcomeNoun(o), outcomeNoun(n))})
	}

	// The risky-files list: the "changes these files" line's own list, and
	// the files that count as risky at all.
	if i, k := riskyLine(saved), riskyLine(now); i >= 0 && k >= 0 {
		if c, ok := riskyFilesChange(saved.Rules[i].When.Touches, now.Rules[k].When.Touches); ok {
			risky = append(risky, Change{ChangeRiskyFiles, c})
		}
	}
	if gone := missing(saved.RiskyPaths(), now.RiskyPaths()); len(gone) > 0 {
		loose = append(loose, looser{0, fmt.Sprintf("Looser: no line lists %s any more%s, so those files no longer count as risky.", firstFew(gone), o.listedIn())})
	}

	// The accounts trusted as reviewer agents (named with the level of the
	// reviewer list), merge.agent_checks and merge.needs_no_tests.
	for _, c := range ReviewersChanges(saved, now) {
		if c.Kind == ChangeLooser {
			loose = append(loose, looser{0, Origin{Now: o.Reviewers}.WithNow(c.Text)})
		} else {
			stricter = append(stricter, c)
		}
	}
	for _, c := range AgentChecksChanges(saved, now) {
		if c.Kind == ChangeLooser {
			loose = append(loose, looser{0, o.WithNow(c.Text)})
		} else {
			stricter = append(stricter, c)
		}
	}
	// "Needs no tests" comes first among the "Looser:" lines (trust
	// design, section 8: "Adding a pattern shows "Looser:" first"): its
	// pull requests may merge with no tests at all.
	for _, c := range NeedsNoTestsChanges(saved, now) {
		if c.Kind == ChangeLooser {
			loose = append(loose, looser{noTestsRank, o.WithNow(c.Text)})
		} else {
			stricter = append(stricter, c)
		}
	}

	slices.SortStableFunc(loose, func(x, y looser) int { return y.rank - x.rank })
	var out []Change
	seen := map[string]bool{}
	for _, l := range loose {
		if !seen[l.text] {
			seen[l.text] = true
			out = append(out, Change{ChangeLooser, l.text})
		}
	}
	if len(loose) == 0 {
		out = append(out, Change{ChangeNothingLooser, "Nothing gets looser."})
	}
	for _, list := range [][]Change{removed, moved, added, changed, stricter, risky} {
		out = append(out, list...)
	}
	return out
}

// TestsLineFirst reports whether p's first line is "When tests fail or
// haven't run → nothing merges". Customize shows the moved tests line as a
// pending change when it isn't (MoveTestsFirst).
func TestsLineFirst(p Policy) bool {
	return len(p.Rules) > 0 && isTestsLine(p.Rules[0])
}

// MoveTestsFirst is p with its tests line moved to the top, or "Tests not
// passing: nobody merges it" added there when p has none. The other lines
// keep their order.
func MoveTestsFirst(p Policy) Policy {
	p.Rules = slices.Clone(p.Rules)
	return testsFirst(p)
}

// inOrder marks the most entries of order that are already in increasing
// order (a longest increasing run, not necessarily next to each other): the
// lines that kept their place. The others moved. Among runs of the same
// length it keeps the most entries that weren't dragged (dragged[i]), so
// the lines the person moved are the ones called moved.
func inOrder(order []int, dragged []bool) []bool {
	n := len(order)
	// Each entry weighs n+1, plus 1 when not dragged: the longest run
	// always weighs most, and then the one with fewest dragged lines.
	weight := func(i int) int {
		if i < len(dragged) && dragged[i] {
			return n + 1
		}
		return n + 2
	}
	length, prev := make([]int, n), make([]int, n)
	best := -1
	for i := range order {
		length[i], prev[i] = weight(i), -1
		for j := range i {
			if order[j] < order[i] && length[j]+weight(i) > length[i] {
				length[i], prev[i] = length[j]+weight(i), j
			}
		}
		if best < 0 || length[i] > length[best] {
			best = i
		}
	}
	stay := make([]bool, n)
	for i := best; i >= 0; i = prev[i] {
		stay[i] = true
	}
	return stay
}

// firstTestsLine is the index of p's first tests line, or -1.
func firstTestsLine(p Policy) int {
	return slices.IndexFunc(p.Rules, isTestsLine)
}

// pairLines says which saved line each line of now stands for (-1: a new
// line), for the sentences only (whether something gets looser doesn't
// depend on it): first the lines that are exactly the same, then the ones
// with the same conditions (the outcome changed), then the ones with the
// same name (the conditions changed). Each saved line stands for one line
// at most, the earliest that fits.
func pairLines(saved, now Policy) []int {
	pair := make([]int, len(now.Rules))
	for k := range pair {
		pair[k] = -1
	}
	used := map[int]bool{}
	try := func(fits func(s, n Rule) bool) {
		for k, n := range now.Rules {
			if pair[k] >= 0 {
				continue
			}
			for j, s := range saved.Rules {
				if !used[j] && fits(s, n) {
					pair[k], used[j] = j, true
					break
				}
			}
		}
	}
	try(func(s, n Rule) bool { return sameCond(s.When, n.When) && s.Then.normalize() == n.Then.normalize() })
	try(func(s, n Rule) bool { return sameCond(s.When, n.When) })
	try(func(s, n Rule) bool {
		return strings.TrimSpace(s.Name) != "" && fold(strings.TrimSpace(s.Name)) == fold(strings.TrimSpace(n.Name))
	})
	return pair
}

// strictestSaved is the strictest outcome the saved lines could give a pull
// request that meets c and reaches line k of now (k == len(now.Rules) for
// "Everything else"), and which saved line gives it (-1: "Everything else").
// The saved lines in order: one that every such pull request stops at an
// earlier line of now for is left out, and so is one that contradicts c;
// after one that every pull request meeting c surely meets, no later saved
// line (nor "Everything else") can decide it. ok is false when no pull
// request can reach line k: c always meets an earlier line of now.
//
// Outcomes are only partly ordered (looserThan): among the outcomes the
// saved lines could give, it picks the strictest one that out, the new
// outcome, is looser than, when there is one; otherwise the strictest.
// savedCandidates are the saved lines (indexes, -1 for "Everything else")
// that could decide a pull request meeting c that reaches line k of now,
// in order, as strictestSaved reads them; ok is false when no pull request
// can reach line k.
func savedCandidates(saved, now Policy, k int, c Cond) ([]int, bool) {
	earlier := now.Rules[:k]
	for _, e := range earlier {
		if implies(c, e.When) {
			return nil, false
		}
	}
	var out []int
	for i, r := range saved.Rules {
		if slices.ContainsFunc(earlier, func(e Rule) bool { return implies(r.When, e.When) }) {
			if implies(c, r.When) {
				return nil, false
			}
			continue
		}
		if contradicts(c, r.When) {
			continue
		}
		out = append(out, i)
		if implies(c, r.When) {
			return out, true
		}
	}
	return append(out, -1), true
}

func strictestSaved(saved, now Policy, k int, c Cond, out Outcome) (Outcome, int, bool) {
	earlier := now.Rules[:k]
	for _, e := range earlier {
		if implies(c, e.When) {
			return Outcome{}, 0, false
		}
	}
	var worst Outcome
	at, found := -1, false
	pick := func(o Outcome, i int) {
		o = o.normalize()
		if !found {
			worst, at, found = o, i, true
			return
		}
		switch lw, lo := looserThan(out, worst), looserThan(out, o); {
		case lo && !lw, lo == lw && strictness(o) > strictness(worst):
			worst, at = o, i
		}
	}
	for i, r := range saved.Rules {
		if slices.ContainsFunc(earlier, func(e Rule) bool { return implies(r.When, e.When) }) {
			if implies(c, r.When) {
				// Every pull request meeting c meets an earlier line of now.
				return Outcome{}, 0, false
			}
			continue
		}
		if contradicts(c, r.When) {
			continue
		}
		pick(r.Then, i)
		if implies(c, r.When) {
			return worst, at, true
		}
	}
	pick(saved.Default, -1)
	return worst, at, true
}

// causeText says why line k of now (or "Everything else") gets looser when
// the line itself is the same: saved line w, which gave those pull
// requests was, went, moved below it or no longer matches them. When it
// names a line's new conditions, it marks that line in condSaid.
func causeText(saved, now Policy, o Origin, keptSaved map[int]int, condSaid map[int]bool, k, w int, was, out Outcome) string {
	here := `"Everything else"`
	if k < len(now.Rules) {
		here = lineLabel(now, k)
	}
	if w < 0 {
		return fmt.Sprintf("Looser: some pull requests %s now decides got %s before, now %s.", here, o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
	}
	m, kept := keptSaved[w]
	switch {
	case !kept:
		return fmt.Sprintf("Looser: %s goes; those pull requests can now get: %s.",
			o.was(fmt.Sprintf("%s (%s: %s)", savedLabel(saved, w), condText(saved.Rules[w].When), outcomeShort(saved.Rules[w].Then))), o.now(outcomeShort(out)))
	case m > k:
		return fmt.Sprintf("Looser: %s now comes before %s; pull requests both match got %s, now %s.",
			here, lineLabel(now, m), o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
	case !sameCond(saved.Rules[w].When, now.Rules[m].When):
		condSaid[m] = true
		return fmt.Sprintf("Looser: %s now checks %s (was %s); pull requests it no longer matches can now get: %s.",
			lineLabel(now, m), condText(now.Rules[m].When), o.was(condText(saved.Rules[w].When)), o.now(outcomeShort(out)))
	}
	return fmt.Sprintf("Looser: some pull requests %s now decides got %s before, now %s.", here, o.was(outcomeNoun(was)), o.now(outcomeNoun(out)))
}

// listedIn names both sides of a pattern that only the saved rules list:
// " (listed in the rules from A, not in the rules from B)". With one side
// unknown it says nothing, as there is no pair to name.
func (o Origin) listedIn() string {
	if o.Was == "" || o.Now == "" {
		return ""
	}
	return " (listed in the rules from " + o.Was + ", not in the rules from " + o.Now + ")"
}

// lineLabel names line k of p: its name in quotes, or "line 3".
func lineLabel(p Policy, k int) string {
	if name := strings.TrimSpace(p.Rules[k].Name); name != "" {
		return quoted(name)
	}
	return fmt.Sprintf("line %d", k+1)
}

// savedLabel names saved line i with its place: `line 2 "Docs"`.
func savedLabel(p Policy, i int) string {
	what := fmt.Sprintf("line %d", i+1)
	if name := strings.TrimSpace(p.Rules[i].Name); name != "" {
		what += " " + quoted(name)
	}
	return what
}
