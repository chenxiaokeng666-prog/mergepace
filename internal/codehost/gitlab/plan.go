package gitlab

import "github.com/mergepace/mergepace/internal/codehost"

// PlanNeeded is the plan GitLab needs before a project can require
// Mergepace's check (commit status `mergepace`) as an external status check.
const PlanNeeded = "GitLab Ultimate"

var _ codehost.Biller = (*Adapter)(nil)

// Plan names the plan that allows requiring Mergepace's check.
func (*Adapter) Plan() string { return PlanNeeded }

// Billing gives no link yet: the address of a group's billing page on
// GitLab.com couldn't be confirmed from GitLab's own docs, and a guessed
// address could send a person to the wrong page. On a self-managed server the
// plan is the server's licence, which has no page to fill in for a group. The
// page keeps its plain words either way.
func (*Adapter) Billing(group string) []codehost.Link { return nil }
