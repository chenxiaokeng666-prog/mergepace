package match

import (
	"slices"
	"testing"
)

func TestTestFilesOf(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		p    string
		want []string
	}{
		{"x.go", []string{"x_test.go"}},
		{"dir/x.go", []string{"dir/x_test.go"}},
		{"internal/web/repo.go", []string{"internal/web/repo_test.go"}},
		{"x_test.go", nil},
		{"dir/x_test.go", nil},
		{"*.go", nil},
		{"dir/*.go", nil},
		{"dir/x?.go", nil},
		{"dir/[ab].go", nil},
		{"x.ts", nil},
		{"internal/web", nil},
		{"internal/web/", nil},
		{"x.go/", nil},
		{".go", nil},
		{"dir/.go", nil},
		{"x.gopher", nil},
		{"", nil},
	} {
		if got := TestFilesOf(c.p); !slices.Equal(got, c.want) {
			t.Errorf("TestFilesOf(%q) = %q, want %q", c.p, got, c.want)
		}
	}
}

func TestIsTestFile(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]bool{
		"x_test.go": true, "dir/x_lru_test.go": true,
		"x.go": false, "_test.go": false, "dir/*_test.go": false,
		"dir/": false, "x_test.ts": false, "": false,
	} {
		if got := IsTestFile(p); got != want {
			t.Errorf("IsTestFile(%q) = %v, want %v", p, got, want)
		}
	}
}
