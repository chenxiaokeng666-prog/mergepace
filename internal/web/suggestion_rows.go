package web

import "github.com/mergepace/mergepace/internal/replay"

// DoneRows and TodoRows are the Report's two suggestion lists as the shared
// rows: the title, what it is based on, and for a to-do its one action (or,
// with no page to act on yet, the plain "not available" line).
func (g suggestionGroups) DoneRows() []uiRow { return suggestionRows(g.Done) }
func (g suggestionGroups) TodoRows() []uiRow { return suggestionRows(g.Todo) }

func suggestionRows(list []suggestionView) []uiRow {
	rows := make([]uiRow, 0, len(list))
	for _, v := range list {
		r := uiRow{Title: v.Title, Line: v.Evidence}
		switch {
		case v.Post != "":
			// A plain post: the answer redirects to the pull request.
			r.Action = &uiAction{Label: v.Label, Post: v.Post, Plain: true}
		case v.Href != "":
			r.Action = &uiAction{Label: v.Label, Href: v.Href}
		case v.Unavailable:
			r.Line += " " + replay.NotAvailable
		}
		rows = append(rows, r)
	}
	return rows
}
