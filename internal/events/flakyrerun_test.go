package events

import (
	"strings"
	"testing"
)

func TestFlakyRerunDetail(t *testing.T) {
	t.Parallel()
	d := FlakyRerunDetail("ABCDEF0123456789abcdef", "  TestRace\nflaky  ")
	if d != "abcdef012345 TestRace flaky" {
		t.Fatalf("detail %q", d)
	}
	head, test := ParseFlakyRerun(d)
	if head != "abcdef012345" || test != "TestRace flaky" {
		t.Fatalf("parsed %q %q", head, test)
	}
	long := FlakyRerunDetail("abc", strings.Repeat("é", FlakyRerunTestMax+10))
	if _, test := ParseFlakyRerun(long); len([]rune(test)) != FlakyRerunTestMax {
		t.Fatalf("test kept %d characters, want %d", len([]rune(test)), FlakyRerunTestMax)
	}
}
