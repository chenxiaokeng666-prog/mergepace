package agentrules

import (
	"strings"
	"testing"
)

func TestCheckPrincipleReferences(t *testing.T) {
	t.Parallel()
	refs := []Reference{{Source: "git", Address: "acme/app:docs/arch.md", Title: "Architecture"}}
	named := func(names ...string) []Block {
		return []Block{{Title: "No raw http", Text: "Use the shared client.",
			Principle: Principle{CheckedBy: ByReviewer, References: names}}}
	}
	if err := CheckPrincipleReferences("acme/app", named("git:acme/app:docs/arch.md"), refs); err != nil {
		t.Fatalf("a listed reference was refused: %v", err)
	}
	err := CheckPrincipleReferences("acme/app", named("git:acme/app:docs/other.md"), refs)
	if err == nil || !strings.Contains(err.Error(), "doesn't list") || !strings.Contains(err.Error(), "Add it under References") {
		t.Fatalf("an unlisted reference: %v", err)
	}
	if err := CheckPrincipleReferences("acme/app", named("git:acme/app:docs/arch.md", "git:acme/app:docs/arch.md"), refs); err == nil {
		t.Fatal("a reference named twice was accepted")
	}
	if err := CheckPrincipleReferences("acme/app", named(), refs); err != nil {
		t.Fatalf("no references: %v", err)
	}
}

func TestPrincipleTouches(t *testing.T) {
	t.Parallel()
	p := Principle{CheckedBy: ByReviewer, AppliesTo: []string{"internal/integration/**"}}
	if !p.Touches([]string{"internal/integration/client.go"}) || p.Touches([]string{"docs/guide.md"}) {
		t.Fatal("applies to not matched against the files")
	}
	if !(Principle{CheckedBy: ByReviewer}).Touches([]string{"docs/guide.md"}) {
		t.Fatal("a principle without applies to touches every file")
	}
}

func TestReferencesMakeAPrincipleAndAreKept(t *testing.T) {
	t.Parallel()
	b := Block{Title: "T", Text: "x", Principle: Principle{References: []string{" git:a:b "}}}
	if !b.IsPrinciple() {
		t.Fatal("references alone should make a principle")
	}
	got := Clean([]Block{b})[0]
	if len(got.References) != 1 || got.References[0] != "git:a:b" {
		t.Fatalf("cleaned references %q", got.References)
	}
}
