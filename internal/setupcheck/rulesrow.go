package setupcheck

// The optional Setup rows about Rules for agents and References
// (docs/design/projects, "Finding the gaps" › Repository). Both are
// warnings: they never count against "Setup is done" and block no task or
// merge. They keep facts only, from what Mergepace has saved (the levels'
// rules and the references' saved states), so building them reads nothing
// from the git host.
const (
	// KeyRules is the "Rules for agents" row: shown while only the
	// server's rules apply.
	KeyRules = "agent_rules"
	// KeyReferences is the "References" row: shown while a saved
	// reference can't be read.
	KeyReferences = "agent_references"
)

// UnreadableRef is one reference whose last read failed, as the References
// row keeps it.
type UnreadableRef struct {
	// Ref is the reference as people read it ("git:acme/docs/RULES.md").
	Ref string `json:"ref"`
	// Why is the saved reason it couldn't be read.
	Why string `json:"why"`
	// Level is where it is listed ("server", "organization", "project" or
	// "repository"), and Name the organization's or project's name.
	Level string `json:"level"`
	Name  string `json:"name,omitempty"`
	// Href is the page of the level that lists it, where it is fixed. The
	// page fills it in; the check doesn't know addresses.
	Href string `json:"href,omitempty"`
}

// UnreadableRefs is a References row's list. It is a pointer in Row so a
// Row stays comparable.
type UnreadableRefs struct {
	Refs []UnreadableRef `json:"refs"`
}

// RulesRow is the row for a repository where no organization, project or
// repository sets rules. line is what applies instead, in words ("Only the
// starter rules apply here.").
func RulesRow(line string, v ...string) Row {
	return Row{Key: KeyRules, State: Optional, Title: line, Detail: say("rules.detail", v...)}
}

// ReferencesRow is the row for the references that can't be read: ok is
// false (no row) when there are none.
func ReferencesRow(bad []UnreadableRef, v ...string) (Row, bool) {
	if len(bad) == 0 {
		return Row{}, false
	}
	title := say("references.title.one", v...)
	if len(bad) > 1 {
		title = say("references.title.many", v...)
	}
	return Row{Key: KeyReferences, State: Optional, Title: title,
		Detail: say("references.detail", v...), Refs: &UnreadableRefs{Refs: bad}}, true
}
