package bitbucket

import "github.com/mergepace/mergepace/internal/codehost"

var _ codehost.CodeownersReader = (*Adapter)(nil)

// CodeownersPaths is where Bitbucket Cloud's code owners feature reads
// CODEOWNERS from, first match wins: the repository root, then
// .bitbucket/ (the two places Bitbucket's documentation names; not
// .github/ or .gitlab/).
func (*Adapter) CodeownersPaths() []string {
	return []string{"CODEOWNERS", ".bitbucket/CODEOWNERS"}
}
