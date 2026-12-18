package bitbucket

import "github.com/mergepace/mergepace/internal/codehost"

// PlanNeeded is the plan Bitbucket Cloud needs before a merge can be blocked
// on failed builds (merge checks that block).
const PlanNeeded = "Bitbucket Premium"

var _ codehost.Biller = (*Adapter)(nil)

// Plan names the plan that allows blocking merges on failed builds.
func (*Adapter) Plan() string { return PlanNeeded }

// Billing gives no link: Atlassian's docs describe where a workspace's plan is
// changed (workspace settings, Plans and billing) but give no address that
// could be filled in with the workspace, and a guessed address could send a
// person to the wrong page. The page keeps its plain words instead.
func (*Adapter) Billing(owner string) []codehost.Link { return nil }
