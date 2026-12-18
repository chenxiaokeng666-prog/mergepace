package dispatch

// Tier is how strong an agent a start needs (#82): a light one for small,
// low-risk work, a strong one for big or risky work. Mergepace never names a
// model: each launcher is given a tier by its owner.
type Tier string

// Tiers, weakest first.
const (
	TierLight    Tier = "light"
	TierStandard Tier = "standard"
	TierStrong   Tier = "strong"
)

// tiers is every tier, weakest first: the order of the upward fallback.
var tiers = []Tier{TierLight, TierStandard, TierStrong}

// ParseTier reads a tier; anything else (empty included) is standard.
func ParseTier(s string) Tier {
	switch Tier(s) {
	case TierLight, TierStrong:
		return Tier(s)
	}
	return TierStandard
}

// rank is the tier's place, weakest first.
func (t Tier) rank() int {
	for i, x := range tiers {
		if x == t {
			return i
		}
	}
	return 1 // standard
}

// Label is the tier in the screens' words.
func (t Tier) Label() string {
	switch t {
	case TierLight:
		return "For small, low-risk tasks"
	case TierStrong:
		return "For big or risky tasks"
	}
	return "For most tasks"
}

// launcherTier is the tier of launcher to use for a start that needs need:
// need itself, or the nearest stronger one with a usable launcher, never a
// weaker one (#82: risky work never goes to a weaker agent). ok is false
// when no launcher of need or stronger can be used.
func launcherTier(counts map[Tier]int, need Tier) (Tier, bool) {
	for _, t := range tiers[ParseTier(string(need)).rank():] {
		if counts[t] > 0 {
			return t, true
		}
	}
	return "", false
}

// stronger is the next stronger tier; ok is false for the strongest.
func stronger(t Tier) (Tier, bool) {
	i := ParseTier(string(t)).rank() + 1
	if i >= len(tiers) {
		return "", false
	}
	return tiers[i], true
}

// TierAtMost reports whether work of tier t may go to an agent of tier max.
func TierAtMost(t, max Tier) bool {
	return ParseTier(string(t)).rank() <= ParseTier(string(max)).rank()
}
