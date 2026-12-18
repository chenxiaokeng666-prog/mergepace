package events

import "strings"

// A start_empty event's Detail may end with two more fields after the
// skipped tasks (#6453): "rule=<the start's dispatcher rule>" and
// "why=<next_task's reason>". They say whether a whole run was wasted (a
// new_work start that found nothing) or a run that did its job (a merge,
// checks or fixer run) asked once more at the end and found nothing. Old
// events have neither.
const (
	startEmptyRulePrefix = "rule="
	startEmptyWhyPrefix  = "why="
)

// startEmptyCode is true for a rule or reason code: lower case letters,
// digits and "_" ("new_work", "pace_reached"), at most 24 long.
func startEmptyCode(s string) bool {
	if s == "" || len(s) > 24 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return false
		}
	}
	return true
}

// StartEmptyDetailFor is StartEmptyDetail with the start's rule and the
// next_task answer's reason added. A rule or reason that isn't a plain
// code is left out (never text from outside).
func StartEmptyDetailFor(tier, kinds string, skips []StartEmptySkip, rule, why string) string {
	d := StartEmptyDetail(tier, kinds, skips)
	if len(strings.Fields(d)) < 3 {
		// Keep the fields in place: the skipped-tasks field is "-" when none.
		d += " -"
	}
	if startEmptyCode(rule) {
		d += " " + startEmptyRulePrefix + rule
	}
	if startEmptyCode(why) {
		d += " " + startEmptyWhyPrefix + why
	}
	return d
}

// StartEmptyRuleWhy reads the rule and reason a start_empty Detail carries:
// "" for each that an old event, or one with nothing readable, lacks.
func StartEmptyRuleWhy(detail string) (rule, why string) {
	for _, f := range strings.Fields(strings.ToLower(detail)) {
		switch {
		case strings.HasPrefix(f, startEmptyRulePrefix) && startEmptyCode(f[len(startEmptyRulePrefix):]):
			rule = f[len(startEmptyRulePrefix):]
		case strings.HasPrefix(f, startEmptyWhyPrefix) && startEmptyCode(f[len(startEmptyWhyPrefix):]):
			why = f[len(startEmptyWhyPrefix):]
		}
	}
	return rule, why
}
