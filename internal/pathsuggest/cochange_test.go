package pathsuggest

import (
	"fmt"
	"slices"
	"testing"
)

// history makes n merges numbered from first, each changing files.
func history(first, n int, files ...string) []Merge {
	var out []Merge
	for i := range n {
		out = append(out, Merge{Number: first + i, Files: files})
	}
	return out
}

func paths(cs []CoChange) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Path)
	}
	return out
}

func TestCoChanged(t *testing.T) {
	t.Parallel()
	tree := []string{"a.go", "a_test.go", "b.go", "c.go"}
	cases := []struct {
		name   string
		merges []Merge
		tree   []string
		file   string
		want   []string
	}{
		{"below five merges", history(1, 4, "a.go", "b.go"), tree, "a.go", nil},
		{"five merges", history(1, 5, "a.go", "b.go"), tree, "a.go", []string{"b.go"}},
		{"exactly 60 percent", append(history(1, 3, "a.go", "b.go"), history(10, 2, "a.go")...), tree, "a.go", []string{"b.go"}},
		{"below 60 percent", append(history(1, 2, "a.go", "b.go"), history(10, 3, "a.go")...), tree, "a.go", nil},
		{"merges without the file do not count", append(history(1, 5, "a.go", "b.go"), history(20, 50, "c.go")...), tree, "a.go", []string{"b.go"}},
		{"seen twice counts once", append(history(1, 4, "a.go", "b.go"), history(1, 4, "a.go", "b.go")...), tree, "a.go", nil},
		{"deleted file drops out", history(1, 5, "a.go", "b.go", "gone.go"), tree, "a.go", []string{"b.go"}},
		{"asked file not in tree", history(1, 5, "gone.go", "b.go"), tree, "gone.go", nil},
		{"unclean names", history(1, 5, "./a.go", "/b.go"), tree, "a.go", []string{"b.go"}},
		{"ties by path", history(1, 5, "a.go", "c.go", "b.go"), tree, "a.go", []string{"b.go", "c.go"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := paths(CoChanged(tc.file, tc.merges, tc.tree))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCoChangedOrderAndLabel(t *testing.T) {
	t.Parallel()
	tree := []string{"a.go", "b.go", "c.go"}
	merges := append(history(1, 5, "a.go", "c.go"), history(10, 3, "a.go", "b.go", "c.go")...)
	got := CoChanged("a.go", merges, tree)
	want := []CoChange{
		{Path: "c.go", Merges: 8, Share: 100, Source: SourceHistory},
		{Path: "b.go", Merges: 3, Share: 37, Source: SourceHistory},
	}
	// b.go is at 37%: below the threshold, so only c.go stays.
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got %+v, want %+v", got, want[:1])
	}
}

func TestCoChangedCaps(t *testing.T) {
	t.Parallel()

	t.Run("max paths, highest share first", func(t *testing.T) {
		t.Parallel()
		tree := []string{"a.go"}
		var files []string
		for i := range MaxPaths + 5 {
			f := fmt.Sprintf("f%02d.go", i)
			tree = append(tree, f)
			files = append(files, f)
		}
		// f00 changes in all 10 merges; the rest in 6 of 10.
		merges := history(1, 6, append([]string{"a.go"}, files...)...)
		merges = append(merges, history(10, 4, "a.go", "f00.go")...)
		got := CoChanged("a.go", merges, tree)
		if len(got) != MaxPaths {
			t.Fatalf("got %d paths, want %d", len(got), MaxPaths)
		}
		if got[0].Path != "f00.go" || got[1].Path != "f01.go" {
			t.Fatalf("order: %v", paths(got))
		}
	})

	t.Run("only the newest merges are read", func(t *testing.T) {
		t.Parallel()
		tree := []string{"a.go", "b.go"}
		// The newest MaxMerges lack b.go; older merges with it are ignored.
		merges := history(1000, MaxMerges, "a.go")
		merges = append(merges, history(1, 50, "a.go", "b.go")...)
		if got := CoChanged("a.go", merges, tree); got != nil {
			t.Fatalf("got %v, want nothing", got)
		}
	})

	t.Run("only the first files of a merge are read", func(t *testing.T) {
		t.Parallel()
		tree := []string{"a.go", "b.go", "late.go"}
		files := []string{"a.go", "b.go"}
		for i := 0; len(files) < MaxMergeFiles; i++ {
			files = append(files, fmt.Sprintf("x%d.go", i))
		}
		files = append(files, "late.go")
		got := paths(CoChanged("a.go", history(1, 5, files...), tree))
		if !slices.Equal(got, []string{"b.go"}) {
			t.Fatalf("got %v, want [b.go]", got)
		}
	})
}
