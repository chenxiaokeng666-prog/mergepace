package pathsuggest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSuggest(t *testing.T) {
	t.Parallel()
	folders := []string{"internal", "internal/web", "docs", "docs/guide"}
	files := []string{"internal/web/page.go", "internal/web/page_test.go", "internal/web/util.go",
		"docs/guide/a.md", "cmd/x/main.go", "cmd/y/main.go", "README.md"}
	many := []string{}
	var manyFiles []string
	for i := range 12 {
		manyFiles = append(manyFiles, fmt.Sprintf("f%d.txt", i))
		many = append(many, fmt.Sprintf("f%d.txt", i))
	}
	cases := []struct {
		name, title, body string
		files             []string
		want              []string
	}{
		{"backticks", "Fix `internal/web/util.go`", "", nil, []string{"internal/web/util.go"}},
		{"plain text with test file", "Change internal/web/page.go.", "", nil, []string{"internal/web/page.go", "internal/web/page_test.go"}},
		{"folder", "Update docs/guide/ pages", "", nil, []string{"docs/guide/**"}},
		{"folder glob", "", "see `docs/**`", nil, []string{"docs/**"}},
		{"not in tree", "Touch nope/x.go and docs/zzz/", "", nil, nil},
		{"dot slash", "./README.md", "", nil, []string{"README.md"}},
		{"leading slash", "/README.md", "", nil, []string{"README.md"}},
		{"windows separators", `internal\web\util.go`, "", nil, []string{"internal/web/util.go"}},
		{"duplicates", "README.md and `README.md`", "README.md", nil, []string{"README.md"}},
		{"bare unique name", "edit util.go", "", nil, []string{"internal/web/util.go"}},
		{"bare ambiguous name", "edit main.go", "", nil, nil},
		{"bare folder word is not a guess", "internal docs", "", nil, nil},
		{"file under folder dropped", "docs/ and docs/guide/a.md", "", nil, []string{"docs/**"}},
		{"empty", "", "", nil, nil},
		{"order follows text", "README.md", "then internal/web/util.go", nil, []string{"README.md", "internal/web/util.go"}},
		{"more than 10", "", strings.Join(many, " "), manyFiles, many[:10]},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			fs := files
			if c.files != nil {
				fs = c.files
			}
			got := Suggest(c.title, c.body, folders, fs)
			if !slices.Equal(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestSuggestReadsOnly64KB(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("x ", MaxText) + " README.md"
	if got := Suggest("", body, nil, []string{"README.md"}); got != nil {
		t.Fatalf("read past the cap: %q", got)
	}
}
