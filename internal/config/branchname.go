package config

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefaultBranchName is the pattern of the branch Mergepace suggests for a
// task when a repository sets none (agents.branch_name).
const DefaultBranchName = "{type}/{issue}-{slug}"

const (
	// MaxBranchName is the most characters of a branch name pattern.
	MaxBranchName = 100
	// MaxBranchTypes is the most entries of agents.branch_types.
	MaxBranchTypes = 50
	// MaxBranchTypeKey is the most characters of a label or title prefix
	// in agents.branch_types.
	MaxBranchTypeKey = 60
)

var branchTypeRe = regexp.MustCompile(`^[a-z0-9-]{1,20}$`)

// BranchNameOrDefault is pattern when it can be used (BranchNameError says
// nothing), else DefaultBranchName: a bad value read from a file or saved
// settings never leaves a task without a branch. An empty pattern is not
// set, and also gives the default.
func BranchNameOrDefault(pattern string) string {
	if pattern == "" || BranchNameError(pattern) != nil {
		return DefaultBranchName
	}
	return pattern
}

// BranchNameError says in plain words why pattern can't be a branch name
// pattern, or nil when it can (an empty pattern means the default). A
// pattern is plain text with {type}, {issue}, {slug} and {task}; it must
// have {issue} or {task}, so two tasks never get one branch, and every name
// it makes must be one git accepts.
func BranchNameError(pattern string) error {
	if pattern == "" {
		return nil
	}
	if utf8.RuneCountInString(pattern) > MaxBranchName || !utf8.ValidString(pattern) {
		return fmt.Errorf("the pattern must be at most %d characters of plain text. Shorten it", MaxBranchName)
	}
	rest := pattern
	for {
		i := strings.IndexAny(rest, "{}")
		if i < 0 {
			break
		}
		j := strings.IndexByte(rest[i:], '}')
		if rest[i] == '}' || j < 0 || strings.Contains(rest[i+1:i+j], "{") {
			return errors.New("a { or } is not in a placeholder. Use {type}, {issue}, {slug} or {task}, and no other braces")
		}
		switch name := rest[i+1 : i+j]; name {
		case "type", "issue", "slug", "task":
		default:
			return fmt.Errorf("{%s} is not a placeholder. Use {type}, {issue}, {slug} or {task}", name)
		}
		rest = rest[i+j+1:]
	}
	if !strings.Contains(pattern, "{issue}") && !strings.Contains(pattern, "{task}") {
		return errors.New("the pattern must have {issue} or {task}, so each task gets its own branch. For example {type}/{issue}-{slug}")
	}
	// Check the names it makes, with the longest values it fills in.
	for _, sample := range []string{"feat", "x"} {
		name := ExpandBranchName(pattern, sample, "1234567", strings.Repeat("a", 40), "1234567")
		if why := BranchNameProblem(name); why != "" {
			return fmt.Errorf("it would make branch names git refuses (%s). Change it, for example to %s", why, DefaultBranchName)
		}
	}
	return nil
}

// ExpandBranchName fills pattern in. An empty slug leaves out the "-"
// before {slug} too, so the name has no dangling dash.
func ExpandBranchName(pattern, typ, issue, slug, task string) string {
	if slug == "" {
		pattern = strings.ReplaceAll(pattern, "-{slug}", "")
	}
	return strings.NewReplacer("{type}", typ, "{issue}", issue, "{slug}", slug, "{task}", task).Replace(pattern)
}

// BranchNameProblem says why git refuses name as a branch name, in a few
// words, or "" when it accepts it (git check-ref-format).
func BranchNameProblem(name string) string {
	switch {
	case name == "":
		return "it is empty"
	case strings.Contains(name, ".."):
		return `it has ".."`
	case strings.HasPrefix(name, "-"):
		return `it starts with "-"`
	case strings.HasPrefix(name, "/"):
		return `it starts with "/"`
	case strings.HasSuffix(name, "/"):
		return `it ends with "/"`
	case strings.Contains(name, "//"):
		return `it has "//"`
	case strings.HasSuffix(name, ".lock"):
		return `it ends with ".lock"`
	case strings.HasSuffix(name, "."):
		return `it ends with "."`
	case strings.Contains(name, "@{"), name == "@":
		return `it has "@{" or is "@"`
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") {
			return `a part starts with "."`
		}
		if strings.HasSuffix(part, ".lock") {
			return `a part ends with ".lock"`
		}
	}
	for _, r := range name {
		switch {
		case r == ' ':
			return "it has a space"
		case r == '~' || r == '^' || r == ':' || r == '?' || r == '*' || r == '[' || r == '\\':
			return fmt.Sprintf("it has %q", string(r))
		case unicode.IsControl(r) || r == 0x7f:
			return "it has a control character"
		}
	}
	return ""
}

// BranchTypesError says why types can't be agents.branch_types, or nil.
// Each key is a label ("enhancement") or a title prefix ending in a colon
// ("Polish:"); each value is a type of 1 to 20 characters from a-z, 0-9
// and "-".
func BranchTypesError(types map[string]string) error {
	if len(types) > MaxBranchTypes {
		return fmt.Errorf("at most %d entries. Remove some", MaxBranchTypes)
	}
	for k, v := range types {
		switch {
		case strings.TrimSpace(k) == "" || strings.TrimSpace(k) == ":":
			return errors.New("a label or title prefix is empty. Give each type a label (enhancement) or a title prefix ending in a colon (\"Polish:\")")
		case utf8.RuneCountInString(k) > MaxBranchTypeKey || !utf8.ValidString(k) || strings.ContainsFunc(k, unicode.IsControl):
			return fmt.Errorf("%q must be at most %d characters of plain text", k, MaxBranchTypeKey)
		case !branchTypeRe.MatchString(v):
			return fmt.Errorf("the type %q for %q must be 1 to 20 characters from a-z, 0-9 and \"-\", for example feat or fix", v, k)
		}
	}
	return nil
}

// CleanBranchTypes is the entries of types that BranchTypesError accepts
// one by one, so one bad entry read from saved settings doesn't turn the
// others off. nil when none is left.
func CleanBranchTypes(types map[string]string) map[string]string {
	var out map[string]string
	for k, v := range types {
		if len(out) >= MaxBranchTypes || BranchTypesError(map[string]string{k: v}) != nil {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out
}
