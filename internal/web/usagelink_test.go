package web

import (
	"strings"
	"testing"
)

// #4136: the sizes are choice cards that save when one is picked, and the
// numbers under them are always there as one stepper each (Custom is the
// card that is checked when they match no size).
func TestUsageSizesAreChoiceCards(t *testing.T) {
	t.Parallel()
	u := newUsageSite(t, "admin")
	page := u.page()
	for _, want := range []string{
		`<form method="post" action="/r/acme/app/agents/usage" hx-post="/r/acme/app/agents/usage" hx-trigger="change"`,
		`class="choices"`, `value="small"`, `value="medium" checked`, `value="large"`,
		`<span class="choice-title">Custom</span>`, `aria-label="One more: Most agents at once"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q\n%s", want, page)
		}
	}
	if strings.Contains(page, ">Set</button>") || strings.Contains(page, "Each number") {
		t.Errorf("the numbers still have a Set button or a fold\n%s", page)
	}
	if strings.Contains(page, `name="custom" value="1" checked`) {
		t.Errorf("Custom is checked while a size is in force")
	}
}

// A number that saves at once is one form: the first button of it is an
// empty one that saves the typed number, so Enter in the box doesn't press −,
// and the form also posts when the typed number changes.
func TestUsageStepperIsOneForm(t *testing.T) {
	t.Parallel()
	u := newUsageSite(t, "admin")
	page := u.page()
	i := strings.Index(page, `id="usage-row-most"`)
	if i < 0 {
		t.Fatalf("no row for Most agents at once\n%s", page)
	}
	row := page[i:]
	row = row[:strings.Index(row, "</form>")]
	first := strings.Index(row, `<button type="submit" class="sr-only" aria-label="Set: Most agents at once"></button>`)
	down := strings.Index(row, `aria-label="One less: Most agents at once"`)
	box := strings.Index(row, `<input type="number" name="most"`)
	up := strings.Index(row, `aria-label="One more: Most agents at once"`)
	if first < 0 || !(first < down && down < box && box < up) || strings.Count(row, "<form") != 1 {
		t.Errorf("the number isn't one form of: Set (hidden), −, box, +\n%s", row)
	}
	// A typed number saves as soon as it changes, with no Set button to find.
	if !strings.Contains(row, `hx-trigger="submit, change"`) {
		t.Errorf("a typed number doesn't save when it changes\n%s", row)
	}
}
