package agentrules

import "fmt"

// Lock is a level's lock on rules for agents (design, "Rules for agents add
// up"): Open lets lower levels add blocks, Locked stops them adding new
// ones. Rules add up, so there is no "only stricter" kind. Blocks already
// set below a locked level keep being sent (Stack never drops them): a
// lock only stops new ones.
type Lock string

// The kinds of lock on rules for agents.
const (
	// Open (the default, also when empty) lets lower levels add blocks.
	Open Lock = "open"
	// Locked stops lower levels adding or changing blocks; they may only
	// remove theirs.
	Locked Lock = "locked"
)

// Locks is whether k stops lower levels adding blocks. A value Mergepace
// doesn't know (added later, or from a newer server copy) counts as
// locked, the strictest (fail closed).
func (k Lock) Locks() bool { return k != "" && k != Open }

// LockName is how a level that locks rules is named in messages and marks:
// its name ("fabrikam"), or "this Mergepace server" for the server.
func LockName(f From) string {
	if f.Name == "" {
		return "this Mergepace server"
	}
	return f.Name
}

// BeforeLockText is how a screen marks a block set below a locked level
// before the lock ("Added before fabrikam locked rules"), or "" when f isn't
// below a lock.
func (f From) BeforeLockText() string {
	if f.AddedBeforeLock == "" {
		return ""
	}
	return "Added before " + f.AddedBeforeLock + " locked rules"
}

// BelowLock decides a save of a level's blocks under a locked level above,
// named lockedBy ("fabrikam", see LockName): was is the level's blocks as
// saved, now the blocks to save, both cleaned (Clean). Removing blocks is
// allowed, and so is keeping them, in any order; anything else is adding a
// block and refused. A block whose content changed counts as adding one
// (design: "an edit counts as adding a new block"), so it is refused with
// the design's words. A principle's id, which Mergepace gives, isn't
// content: only its title, text, roles and how it's checked count. Stricter
// overrides of principles above aren't blocks and aren't checked here.
func BelowLock(lockedBy string, was, now []Block) error {
	used := make([]bool, len(was))
	var added []int // positions in now matching no saved block
	for i, b := range now {
		j := matchBlock(was, used, b)
		if j < 0 {
			added = append(added, i)
			continue
		}
		used[j] = true
	}
	if len(added) == 0 {
		return nil
	}
	removed := 0
	for _, u := range used {
		if !u {
			removed++
		}
	}
	i := added[0]
	name := blockName(i, now[i])
	// As many new blocks as saved ones gone: the first new one replaced
	// one of them, an edit.
	if removed > 0 {
		return fmt.Errorf("%s locked rules: you can remove this block, not change it. %s was changed: put it back as it was, or remove it.", lockedBy, name)
	}
	return fmt.Errorf("%s locked rules: you can't add a rule here. Remove %s, or ask an admin of %s to unlock rules.", lockedBy, name, lockedBy)
}

// matchBlock is the first saved block not used yet with b's content, or -1.
func matchBlock(was []Block, used []bool, b Block) int {
	for j, w := range was {
		if !used[j] && sameContent(w, b) {
			return j
		}
	}
	return -1
}

// sameContent is whether a and b say the same, their principle ids aside.
func sameContent(a, b Block) bool {
	a.ID, b.ID = "", ""
	return equal([]Block{a}, []Block{b})
}

// blockName names a block in a message: `Rule 2 ("Title")`.
func blockName(i int, b Block) string {
	if b.Title == "" {
		return fmt.Sprintf("Rule %d", i+1)
	}
	return fmt.Sprintf("Rule %d (%q)", i+1, clip(b.Title))
}
