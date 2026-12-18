package setupcheck

import (
	"strings"
	"testing"
)

func TestStatusIssueRow(t *testing.T) {
	for _, c := range []struct {
		name    string
		f       StatusIssue
		state   State
		problem string
		title   string
	}{
		{"off", StatusIssue{Host: "GitHub"}, Optional, "", "Tell me on GitHub when something needs me"},
		{"unread file counts as off", StatusIssue{Host: "GitHub", On: NotRead, Allowed: No}, Optional, "", "Tell me on GitHub when something needs me"},
		{"on", StatusIssue{Host: "GitHub", On: Yes, Allowed: Yes}, Done, "", "Mergepace tells you on GitHub when something needs you"},
		{"on, permission not read", StatusIssue{On: Yes}, Done, "", "Mergepace tells you on the code host when something needs you"},
		{"no permission", StatusIssue{Host: "GitHub", On: Yes, Allowed: No}, Problem, "status_issue_permission", "The status issue needs a permission"},
		{"issues off", StatusIssue{Host: "GitHub", On: Yes, Allowed: No, IssuesOff: true}, Problem, "status_issue_issues_off", "Issues are off in this repository"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := StatusIssueRow(c.f)
			if r.Key != KeyStatusIssue || r.State != c.state || r.Problem != c.problem || r.Title != c.title {
				t.Fatalf("got %+v", r)
			}
			if strings.Contains(r.Detail, "{") {
				t.Fatalf("placeholder left: %q", r.Detail)
			}
		})
	}
}
