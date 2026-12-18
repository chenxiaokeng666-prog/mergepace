package setupcheck

// KeyStatusIssue is the row "Tell me on GitHub when something needs me"
// (docs/design/ui, "When you're away"). It isn't one of Rows' rows: the
// facts it needs (the repository's own .mergepace.yml, what the last write
// of the issue got) are gathered where the issue is kept, and the Setup
// page adds it.
const KeyStatusIssue = "status_issue"

// StatusIssue are the facts about one repository's status issue.
type StatusIssue struct {
	// Host is the code host's name ("" reads "the code host").
	Host string
	// On is Yes when the repository's own .mergepace.yml turns the status
	// issue on; a file that couldn't be read counts as off (fail closed).
	On Check
	// Allowed is No when the code host doesn't allow Mergepace to write
	// issues (the permission is missing, or the last write was refused
	// for it); NotRead when it couldn't be read.
	Allowed Check
	// IssuesOff: the last write found issues turned off in the repository.
	IssuesOff bool
}

// StatusIssueRow is the status issue's Setup row: optional while it is off
// (with how to turn it on), a problem when it is on but Mergepace can't
// keep the issue, and done otherwise.
func StatusIssueRow(f StatusIssue) Row {
	v := vars(Facts{Host: f.Host})
	switch {
	case f.On != Yes:
		return Row{Key: KeyStatusIssue, State: Optional, Title: say("status_issue.off.title", v...), Detail: say("status_issue.off.detail", v...)}
	case f.IssuesOff:
		return problem(KeyStatusIssue, "status_issue_issues_off", v, "status_issue_issues_off.detail")
	case f.Allowed == No:
		return problem(KeyStatusIssue, "status_issue_permission", v, "status_issue_permission.detail")
	}
	return done(KeyStatusIssue, v, say("status_issue.detail", v...))
}
