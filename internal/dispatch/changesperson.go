package dispatch

import (
	"fmt"
	"strings"

	"github.com/mergepace/mergepace/internal/wording"
)

// HeldPersonPushes: no builder is started for a pull request's requested
// changes because it changes files agents never edit (agent rules,
// .mergepace.yml, CI files: route.NeedsPersonFiles), so a builder would be
// refused them (#6137). It doesn't end by itself: a person with write
// access pushes the change.
const HeldPersonPushes HoldCode = "person_pushes"

// maxPersonFilesShown is how many of those files the hold's sentence names.
const maxPersonFilesShown = 3

// PersonPushesWhy is the HeldPersonPushes hold's sentence for pull request
// pr, which changes files (the ones agents never edit).
func PersonPushesWhy(pr int, files []string) string {
	shown := files[:min(len(files), maxPersonFilesShown)]
	named := strings.Join(shown, ", ")
	if more := len(files) - len(shown); more > 0 {
		named += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("Changes were asked on #%d, which changes %s (%s): agents never edit these files, so no builder is started for it. A person pushes the change.",
		pr, wording.Plural(len(files), "a file agents never edit", "files agents never edit"), named)
}

// personPushes holds c, a pull request with requested changes that changes
// files agents never edit (ChangeRequest.PersonFiles), and reports whether
// it did: no builder is started, so none is counted or waited for.
func (d *decider) personPushes(c ChangeRequest) bool {
	if len(c.PersonFiles) == 0 {
		return false
	}
	d.holdReason(HeldPersonPushes, c.PR, c.Task, PersonPushesWhy(c.PR, c.PersonFiles))
	return true
}
