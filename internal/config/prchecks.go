package config

import "github.com/mergepace/mergepace/internal/prchecks"

// PRChecklistInForce is the pull request checklist in force under c
// (pr_checklist, #6108): its lines and pattern lists, with the defaults
// for what c leaves unset and for a list Mergepace can't use.
func (c Config) PRChecklistInForce() prchecks.Options {
	return c.PRChecklist.InForce()
}
