package agentname

import (
	"regexp"
	"strings"
	"testing"
)

func TestStable(t *testing.T) {
	for name, want := range map[string]string{
		"builder-a":               "builder-a",
		"  Builder-A ":            "builder-a",
		"builder-a-s-7f3c":        "builder-a",
		"octo/builder-a-s-1111":   "octo/builder-a",
		"Octo/Builder-A-S-7F3C":   "octo/builder-a",
		"builder-a-s-0123456789":  "builder-a",
		"reviewer":                "reviewer",
		"reviewer-2":              "reviewer-2",
		"builder-a-s-1111-s-2222": "builder-a-s-1111", // one start ID only
		"builder-s-a":             "builder-s-a",      // too short to be one
		"builder-s-abc":           "builder-s-abc",
		"builder-s-xyz1":          "builder-s-xyz1", // not hex
		"-s-7f3c":                 "-s-7f3c",        // nothing before it
		"octo/-s-7f3c":            "octo/-s-7f3c",
		"builder-s-7f3c-review":   "builder-s-7f3c-review",  // not at the end
		"builder-a-s-" + hex(33):  "builder-a-s-" + hex(33), // too long
		"builder-a-s-" + hex(32):  "builder-a",
		"builder-a.s-7f3c":        "builder-a.s-7f3c",
		"":                        "",
	} {
		if got := Stable(name); got != want {
			t.Errorf("Stable(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestBase(t *testing.T) {
	for name, want := range map[string]string{
		"builder-a":             "builder-a",
		"  Builder-A ":          "Builder-A",
		"Octo/Builder-A-S-7F3C": "Octo/Builder-A",
		"octo/Éric-builder":     "octo/Éric-builder",
		"octo/Éric-s-1111":      "octo/Éric",
		"ȺȺȺȺȺȺȺȺȺȺ-s-1234":     "ȺȺȺȺȺȺȺȺȺȺ", // longer in lower case
		"builder-s-a":           "builder-s-a",
		"builder-s-xyz1":        "builder-s-xyz1",
		"-s-7f3c":               "-s-7f3c",
		"octo/-s-7f3c":          "octo/-s-7f3c",
		"builder-a -s-1111":     "builder-a", // trimmed again after the cut
		"":                      "",
	} {
		if got := Base(name); got != want {
			t.Errorf("Base(%q) = %q, want %q", name, got, want)
		}
		if got, want := Stable(name), strings.ToLower(want); got != want {
			t.Errorf("Stable(%q) = %q, want %q", name, got, want)
		}
	}
}

func hex(n int) string { return strings.Repeat("a", n) }

func TestSame(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"octo/builder-a-s-1111", "octo/builder-a-s-2222", true},
		{"octo/builder-a-s-1111", "octo/builder-a", true},
		{" Octo/Builder-A ", "octo/builder-a-s-abcd", true},
		{"reviewer", "reviewer-2", false},
		{"octo/builder-a-s-1111", "octo/builder-b-s-1111", false},
		{"octo/builder-a-s-1111", "rev/builder-a-s-1111", false},
		{"builder-s-a", "builder", false}, // only looks like a start ID
		{"builder-s-xyz1", "builder", false},
		// Unicode case folding matches these, as it always did; lowering
		// alone doesn't.
		{"builder-a-s-1111", "builder-a-ſ-1111", true},
		{"octo/ΟΔΟΣ", "octo/οδος", true},
		{"octo/rev-σ", "octo/rev-ς", true},
		{"octo/µ", "octo/μ", true},
		{"octo/rev-σ-s-1111", "octo/rev-ς-s-2222", true},
		{"octo/ΟΔΟΣ", "octo/οδος-s-abcd", true},
		{"reviewer-σ", "reviewer-2", false},
	} {
		if got := Same(tc.a, tc.b); got != tc.want {
			t.Errorf("Same(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// The pattern a database uses agrees with Stable: a name is the stable
// name, StartIDSuffix and hex the pattern matches exactly when Stable takes
// that hex off.
func TestStartIDHexPatternAgreesWithStable(t *testing.T) {
	re := regexp.MustCompile(StartIDHexPattern)
	for _, h := range []string{"7f3c", "0123456789", hex(32), hex(33), "abc", "xyz1", "", "7F3C", "7f3c-x", "7f 3c"} {
		suffix := strings.ToLower(h)
		byPattern := re.MatchString(suffix)
		byStable := Stable("builder-a"+StartIDSuffix+h) == "builder-a"
		if byPattern != byStable {
			t.Errorf("hex %q: pattern says %v, Stable says %v", h, byPattern, byStable)
		}
	}
}

func TestSameTrimsAfterTheStartID(t *testing.T) {
	if !Same("builder-a -s-1111", "builder-a") {
		t.Error(`Same("builder-a -s-1111", "builder-a") is false`)
	}
	// Not transitive with folded pairs, as the doc comment says.
	if !Same("b-a-ſ-1111", "b-a-s-1111") || !Same("b-a-s-1111", "b-a") || Same("b-a-ſ-1111", "b-a") {
		t.Error("folded pairs: Same is not as documented")
	}
}

// #2879: a run's name of its launcher keeps its start ID at the end, so
// two runs of one launcher are one agent and runs of two launchers are two.
func TestOfLauncher(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, launcher, want string }{
		{"reviewer-s-7f3c", "l-2", "reviewer@l-2-s-7f3c"},
		{"octo/reviewer-s-00000000a1", "l-1a2b", "octo/reviewer@l-1a2b-s-00000000a1"},
		{"octo/reviewer", "l-2", "octo/reviewer@l-2"},
		{" reviewer@L-2-s-7f3c ", "l-2", "reviewer@L-2-s-7f3c"}, // already of it
		{"reviewer-s-7f3c", "", "reviewer-s-7f3c"},
		{"reviewer-s-7f3c", "l 2", "reviewer-s-7f3c"},
		{"", "l-2", ""},
	} {
		if got := OfLauncher(c.name, c.launcher); got != c.want {
			t.Errorf("OfLauncher(%q, %q) = %q, want %q", c.name, c.launcher, got, c.want)
		}
	}
	a1, a2 := OfLauncher("reviewer-s-1111aaaa", "l-1"), OfLauncher("reviewer-s-2222bbbb", "l-1")
	b := OfLauncher("reviewer-s-3333cccc", "l-2")
	if !Same(a1, a2) || Same(a1, b) || Stable(a1) != "reviewer@l-1" {
		t.Fatalf("one launcher %q %q, another %q", a1, a2, b)
	}
}

// Plain leaves out the launcher OfLauncher added, and nothing else.
func TestPlain(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"octo/reviewer@l-2-s-7f3c": "octo/reviewer-s-7f3c",
		"octo/reviewer@l-2":        "octo/reviewer",
		"reviewer-s-7f3c":          "reviewer-s-7f3c",
		"@l-2-s-7f3c":              "@l-2-s-7f3c", // nothing before it
		"reviewer@-s-7f3c":         "reviewer@-s-7f3c",
		"reviewer@":                "reviewer@",
		"a@b/c":                    "a@b/c",
	} {
		if got := Plain(name); got != want {
			t.Errorf("Plain(%q) = %q, want %q", name, got, want)
		}
	}
	if n := OfLauncher("octo/reviewer-s-7f3c", "l-9"); Plain(n) != "octo/reviewer-s-7f3c" {
		t.Fatalf("Plain(OfLauncher) = %q", Plain(n))
	}
}
