package setupcheck

// KeyRerun is the row "Re-running main's failed jobs isn't allowed"
// (docs/design/launch, "Flaky tests don't stop the team"): the repository
// turned ci.rerun_failed_on_main on, and the code host refused Mergepace's
// last re-run as not allowed (Noted.RerunRefused). It isn't one of Rows'
// rows: the refusal is noted when the re-run is asked for, and the Setup
// page adds it, next to the status issue's row. Nothing reads the
// permission to find it out.
const KeyRerun = "rerun"

// ProblemRerunNotAllowed is the row's one case.
const ProblemRerunNotAllowed = "rerun_not_allowed"

// RerunRow is the row for a repository whose ci.rerun_failed_on_main is on
// (on) with what was noted about its re-runs (n): a problem when the last
// re-run was refused, and no row otherwise (the setting off, never
// refused, or accepted since): there is nothing to do then.
func RerunRow(on bool, n Noted) (Row, bool) {
	if !on || n.RerunAt.IsZero() || !n.RerunRefused {
		return Row{}, false
	}
	return problem(KeyRerun, ProblemRerunNotAllowed, nil, ProblemRerunNotAllowed+".detail"), true
}
