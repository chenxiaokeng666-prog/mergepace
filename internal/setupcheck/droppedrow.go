package setupcheck

// KeyDroppedStatus is the row "Mergepace ignored a green status from
// <account>" (#5884, #5964): a green commit status was left out only
// because the account that posted it also made commits in the pull
// request, and the repository doesn't trust that pair
// (ci.trusted_statuses). It isn't one of Rows' rows: the Setup page adds
// it from the pairs saved when CI was read, so it asks the code host for
// nothing.
const KeyDroppedStatus = "dropped_status"

// ProblemDroppedStatus is the row's one case.
const ProblemDroppedStatus = "dropped_status"

// DroppedStatusRow is the row for the status name and the account (login)
// whose green status was left out; no row when either is empty. It
// names both and carries them, for the button that opens the Rules page
// with the pair filled in.
func DroppedStatusRow(name, account string) (Row, bool) {
	if name == "" || account == "" {
		return Row{}, false
	}
	v := []string{"{name}", name, "{account}", account}
	r := problem(KeyDroppedStatus, ProblemDroppedStatus, v, ProblemDroppedStatus+".detail")
	r.StatusName, r.StatusAccount = name, account
	return r, true
}
