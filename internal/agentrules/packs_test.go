package agentrules

import "testing"

func TestPacksAreValidAndFitTogether(t *testing.T) {
	t.Parallel()
	var all []Pack
	for _, p := range Packs() {
		all = append(all, p)
		blocks, n, err := AddPacks("this repository", nil, []Pack{p})
		if err != nil || n != len(p.Lines) || len(blocks) != n {
			t.Fatalf("%s alone: %d added, %v", p.ID, n, err)
		}
		for _, l := range p.Lines {
			if l.Says == "" {
				t.Errorf("%s: a line says nothing about what it checks", p.ID)
			}
		}
	}
	// Every pack on one level fits the limits.
	if _, n, err := AddPacks("this repository", nil, all); err != nil || n != 10 {
		t.Fatalf("all packs: %d added, %v", n, err)
	}
}

func TestAddPacksRefusesWhatDoesNotFit(t *testing.T) {
	t.Parallel()
	var full []Block
	for i := 0; i < MaxBlocks-1; i++ {
		full = append(full, Block{Title: "Rule", Text: "x"})
	}
	// Small pull requests has three lines: only one block is free.
	small, _ := PackByID(PackSmall)
	out, n, err := AddPacks("this repository", full, []Pack{small})
	if err == nil || n != 0 || len(out) != len(full) {
		t.Fatalf("got %d added, %d blocks, %v; want a refusal that changes nothing", n, len(out), err)
	}
}

func TestAddPacksTwiceAddsOnce(t *testing.T) {
	t.Parallel()
	tests, _ := PackByID(PackTests)
	once, _, _ := AddPacks("x", nil, []Pack{tests})
	twice, n, err := AddPacks("x", once, []Pack{tests})
	if err != nil || n != 0 || len(twice) != len(once) {
		t.Fatalf("second add: %d added, %d blocks, %v", n, len(twice), err)
	}
}

func TestOutsideCallsLineStartsOff(t *testing.T) {
	t.Parallel()
	sec, _ := PackByID(PackSecurity)
	var off, risky int
	for _, l := range sec.Lines {
		if l.OffUntilPicked {
			off++
			if l.Block.Fails() != Advise {
				t.Errorf("outside calls starts at %s; it must stay off until a folder is picked", l.Block.Fails())
			}
		}
		if l.RiskyFilesRule {
			risky++
		}
	}
	if off != 1 || risky != 1 {
		t.Fatalf("off=%d risky=%d, want 1 and 1", off, risky)
	}
}
