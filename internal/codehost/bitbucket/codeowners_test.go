package bitbucket

import (
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestCodeownersPaths(t *testing.T) {
	t.Parallel()
	var a *Adapter
	want := []string{"CODEOWNERS", ".bitbucket/CODEOWNERS"}
	if got := codehost.CodeownersPaths(a); !slices.Equal(got, want) {
		t.Errorf("CodeownersPaths = %v; want Bitbucket's places in its order %v", got, want)
	}
}
