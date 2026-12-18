package gitlab

import "github.com/mergepace/mergepace/internal/codehost"

var _ codehost.CodeownersReader = (*Adapter)(nil)

// CodeownersPaths is where GitLab reads CODEOWNERS from, first match wins:
// the root, then docs/, then .gitlab/ (not .github/).
func (*Adapter) CodeownersPaths() []string {
	return []string{"CODEOWNERS", "docs/CODEOWNERS", ".gitlab/CODEOWNERS"}
}
