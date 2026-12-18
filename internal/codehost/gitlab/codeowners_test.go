package gitlab

import (
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestCodeownersPaths(t *testing.T) {
	t.Parallel()
	var a *Adapter
	want := []string{"CODEOWNERS", "docs/CODEOWNERS", ".gitlab/CODEOWNERS"}
	if got := codehost.CodeownersPaths(a); !slices.Equal(got, want) {
		t.Errorf("CodeownersPaths = %v; want GitLab's places in its order %v", got, want)
	}
}
