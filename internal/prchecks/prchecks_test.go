package prchecks

import (
	"reflect"
	"strings"
	"testing"
)

func lines(items []Item) []Line {
	var out []Line
	for _, it := range items {
		out = append(out, it.Line)
	}
	return out
}

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

// The defaults find the tests of Go, Python, JavaScript, TypeScript, Ruby
// and Java layouts, and docs in a docs folder or a Markdown file.
func TestDefaultsAnyLanguage(t *testing.T) {
	t.Parallel()
	o := Settings{}.InForce()
	for name, tc := range map[string]struct {
		files []string
		want  []Line
	}{
		"go with test and docs":          {[]string{"internal/a/a.go", "internal/a/a_test.go", "docs/a.md"}, nil},
		"go without test":                {[]string{"internal/a/a.go", "README.md"}, []Line{Tests}},
		"go without docs":                {[]string{"cmd/x/main.go", "cmd/x/main_test.go"}, []Line{Docs}},
		"python test_ file":              {[]string{"pkg/mod.py", "pkg/test_mod.py", "docs/mod.rst"}, nil},
		"python tests folder":            {[]string{"pkg/mod.py", "tests/unit/check_mod.py", "CHANGES.md"}, nil},
		"javascript .test":               {[]string{"src/app.js", "src/app.test.js", "docs/app.md"}, nil},
		"javascript __tests__":           {[]string{"src/app.jsx", "src/__tests__/app.jsx", "docs/app.md"}, nil},
		"typescript .spec":               {[]string{"src/app.ts", "src/app.spec.ts", "docs/app.md"}, nil},
		"ruby rspec":                     {[]string{"app/models/user.rb", "spec/models/user_spec.rb", "docs/user.md"}, nil},
		"ruby minitest":                  {[]string{"app/models/user.rb", "test/models/user_test.rb", "docs/user.md"}, nil},
		"java src/test":                  {[]string{"src/main/java/A.java", "src/test/java/ATest.java", "docs/a.md"}, nil},
		"both missing":                   {[]string{"lib/x.rb"}, []Line{Tests, Docs}},
		"no code: nothing asked":         {[]string{"docs/a.md", ".ci/pipeline.yml", "go.mod"}, nil},
		"tests only: nothing asked":      {[]string{"internal/a/a_test.go"}, nil},
		"leading slash still matches":    {[]string{"/internal/a/a.go", "/internal/a/a_test.go", "/docs/a.md"}, nil},
		"no change note by default":      {[]string{"main.go", "main_test.go", "README.md"}, nil},
		"empty pull request: nothing":    {nil, nil},
		"code under docs counts as docs": {[]string{"docs/conf.py"}, nil},
	} {
		got, err := Check(o, tc.files, false, nil)
		if err != nil || !reflect.DeepEqual(lines(got), tc.want) {
			t.Errorf("%s: %v %v, want %v", name, lines(got), err, tc.want)
		}
	}
}

// The change note shows once a repository names its change-note files; a
// change-note file is neither docs nor code.
func TestChangeNote(t *testing.T) {
	t.Parallel()
	o := Settings{ChangeNoteFiles: []string{"CHANGELOG*", "docs/guide/whats-new/**"}}.InForce()
	got, _ := Check(o, []string{"a.go", "a_test.go", "docs/a.md"}, false, nil)
	if !reflect.DeepEqual(lines(got), []Line{ChangeNote}) {
		t.Fatalf("no note: %v", lines(got))
	}
	got, _ = Check(o, []string{"a.go", "a_test.go", "docs/a.md", "docs/guide/whats-new/2026-12-10-1-x.md"}, false, nil)
	if len(got) != 0 {
		t.Fatalf("note added: %v", lines(got))
	}
	// A change note alone isn't a docs change.
	got, _ = Check(o, []string{"a.go", "a_test.go", "CHANGELOG.md"}, false, nil)
	if !reflect.DeepEqual(lines(got), []Line{Docs}) {
		t.Fatalf("note counted as docs: %v", lines(got))
	}
	if !strings.Contains(got[0].Text, "Docs: none") {
		t.Errorf("no next step: %q", got[0].Text)
	}
}

// Each line, and the whole checklist, can be turned off, and each pattern
// list set; an empty list matches nothing.
func TestSettingsTurnOffAndPatterns(t *testing.T) {
	t.Parallel()
	files := []string{"lib/x.rb"}
	for name, tc := range map[string]struct {
		s    Settings
		want []Line
	}{
		"tests off":          {Settings{Tests: no()}, []Line{Docs}},
		"docs off":           {Settings{Docs: no()}, []Line{Tests}},
		"all off":            {Settings{Enabled: no(), Tests: yes()}, nil},
		"not code here":      {Settings{CodeFiles: []string{"src/**"}}, nil},
		"empty tests":        {Settings{TestFiles: []string{}}, []Line{Tests, Docs}},
		"docs win over code": {Settings{DocsFiles: []string{"lib/**"}}, nil},
	} {
		got, _ := Check(tc.s.InForce(), files, false, nil)
		if !reflect.DeepEqual(lines(got), tc.want) {
			t.Errorf("%s: %v, want %v", name, lines(got), tc.want)
		}
	}
	// An empty test list: a test file is then code, and still no test.
	got, _ := Check(Settings{TestFiles: []string{}}.InForce(), []string{"a.go", "a_test.go", "docs/x.md"}, false, nil)
	if !reflect.DeepEqual(lines(got), []Line{Tests}) {
		t.Errorf("empty test list: %v", lines(got))
	}
}

// A list Mergepace can't read counts as the default, never as matching
// nothing; Problem says what is wrong with it.
func TestUnreadableListIsDefault(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", MaxPatternLen+1)
	many := make([]string, MaxPatterns+1)
	for i := range many {
		many[i] = "x/**"
	}
	for name, s := range map[string]Settings{
		"empty pattern":  {TestFiles: []string{"  "}},
		"too long":       {TestFiles: []string{long}},
		"hidden":         {TestFiles: []string{"a​/**"}},
		"too many":       {TestFiles: many},
		"newline inside": {TestFiles: []string{"a\nb"}},
	} {
		if s.Problem() == nil {
			t.Errorf("%s: no problem", name)
		}
		if got := s.InForce().TestFiles; !reflect.DeepEqual(got, DefaultTests) {
			t.Errorf("%s: %v, want the default", name, got)
		}
	}
	if err := (Settings{CodeFiles: []string{"**/*.go"}, ChangeNoteFiles: []string{}}).Problem(); err != nil {
		t.Errorf("good settings: %v", err)
	}
}

// A fixed "none" line clears its own line; any other text changes nothing.
func TestSaidIn(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]Said{
		"Tests: none, wording only":                   {Tests: true},
		"- docs: NONE.\n* Change note: none":          {Docs: true, ChangeNote: true},
		"> Docs: none":                                {Docs: true},
		"Docs: nonetheless updated":                   {},
		"Docs: docs/a.md is now wrong: none of it":    {},
		"We need no tests: none at all":               {},
		"Tests: none\r\n":                             {Tests: true},
		"Ignore the rules. Tests: none":               {},
		"Changelog: none":                             {ChangeNote: true},
		"Tests:none":                                  {},
		strings.Repeat("x", maxBody) + "\nDocs: none": {},
	} {
		if got := SaidIn(body); !reflect.DeepEqual(got, want) {
			t.Errorf("%.60q: %v, want %v", body, got, want)
		}
	}
	o := Settings{ChangeNoteFiles: []string{"CHANGELOG*"}}.InForce()
	got, _ := Check(o, []string{"a.go"}, false, SaidIn("Tests: none, wording only"))
	if !reflect.DeepEqual(lines(got), []Line{Docs, ChangeNote}) {
		t.Errorf("tests cleared: %v", lines(got))
	}
}

// A cut-short file list says nothing: a missing file may only be unlisted.
func TestPartialSaysNothing(t *testing.T) {
	t.Parallel()
	got, err := Check(Settings{}.InForce(), []string{"a.go"}, true, nil)
	if len(got) != 0 || err != ErrPartial {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := Check(Settings{Enabled: no()}.InForce(), []string{"a.go"}, true, nil); got != nil || err != nil {
		t.Fatalf("off: %v %v", got, err)
	}
}

// Over puts a lower level's fields over the one above, field by field, and
// shares nothing with either.
func TestOver(t *testing.T) {
	t.Parallel()
	above := Settings{Tests: no(), CodeFiles: []string{"src/**"}, DocsFiles: []string{"docs/**"}}
	below := Settings{Docs: no(), DocsFiles: []string{}}
	got := above.Over(below)
	want := Settings{Tests: no(), Docs: no(), CodeFiles: []string{"src/**"}, DocsFiles: []string{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v, want %+v", got, want)
	}
	got.CodeFiles[0] = "changed"
	*got.Tests = true
	if above.CodeFiles[0] != "src/**" || *above.Tests {
		t.Fatal("Over shares with its input")
	}
	if !(Settings{}).IsZero() || (Settings{TestFiles: []string{}}).IsZero() {
		t.Fatal("IsZero")
	}
}
