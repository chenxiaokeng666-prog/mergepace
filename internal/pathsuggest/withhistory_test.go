package pathsuggest

import (
	"slices"
	"testing"
)

func TestWithHistory(t *testing.T) {
	t.Parallel()
	tree := []string{"a.go", "b.go", "c.go", "d.go"}

	t.Run("adds files that changed with a pick and says so", func(t *testing.T) {
		t.Parallel()
		got := WithHistory([]string{"a.go"}, history(1, 5, "a.go", "b.go"), tree)
		want := []Pick{{"a.go", SourceText}, {"b.go", SourceHistory}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if p := PickPaths(got); !slices.Equal(p, []string{"a.go", "b.go"}) {
			t.Fatalf("paths %v", p)
		}
	})

	t.Run("below the thresholds only the text's pick stays", func(t *testing.T) {
		t.Parallel()
		got := WithHistory([]string{"a.go"}, history(1, MinChanges-1, "a.go", "b.go"), tree)
		if want := []Pick{{"a.go", SourceText}}; !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("no merges is the text-only answer", func(t *testing.T) {
		t.Parallel()
		got := WithHistory([]string{"a.go", "dir/**"}, nil, tree)
		if want := []Pick{{"a.go", SourceText}, {"dir/**", SourceText}}; !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if got := WithHistory(nil, history(1, 5, "a.go", "b.go"), tree); len(got) != 0 {
			t.Fatalf("nothing picked, got %v", got)
		}
	})

	t.Run("no duplicates, text first", func(t *testing.T) {
		t.Parallel()
		got := WithHistory([]string{"a.go", "b.go"}, history(1, 5, "a.go", "b.go", "c.go"), tree)
		want := []Pick{{"a.go", SourceText}, {"b.go", SourceText}, {"c.go", SourceHistory}}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	t.Run("keeps the overall cap", func(t *testing.T) {
		t.Parallel()
		files := []string{"a.go"}
		tr := []string{"a.go"}
		for i := 0; i < 20; i++ {
			f := "h" + string(rune('a'+i)) + ".go"
			files = append(files, f)
			tr = append(tr, f)
		}
		got := WithHistory([]string{"a.go"}, history(1, 5, files...), tr)
		if len(got) != MaxPaths || got[0].Path != "a.go" {
			t.Fatalf("got %d picks: %v", len(got), got)
		}
	})
}
