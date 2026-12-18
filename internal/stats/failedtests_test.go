package stats

import (
	"reflect"
	"strings"
	"testing"
)

// assertFailedTests checks FailedTests(log) against want.
func assertFailedTests(t *testing.T, log string, want []FailedTest) {
	t.Helper()
	if got := FailedTests(log); !reflect.DeepEqual(got, want) {
		t.Errorf("FailedTests = %+v, want %+v", got, want)
	}
}

func TestFailedTestsNone(t *testing.T) {
	t.Parallel()
	for _, log := range []string{"", "ok  \texample.com/a\t0.1s\n", "PASS\n"} {
		if got := FailedTests(log); len(got) != 0 {
			t.Errorf("FailedTests(%q) = %v, want none", log, got)
		}
	}
}

func TestFailedTestsGoOne(t *testing.T) {
	t.Parallel()
	log := `=== RUN   TestUsageSave
    usage_test.go:42: want 3, got 2
--- FAIL: TestUsageSave (0.01s)
FAIL
FAIL	example.com/internal/web	1.2s
`
	want := []FailedTest{{Name: "TestUsageSave", File: "usage_test.go", Line: 42}}
	assertFailedTests(t, log, want)
}

func TestFailedTestsGoSubtestsAndDuplicates(t *testing.T) {
	t.Parallel()
	log := `--- FAIL: TestA (0.00s)
    --- FAIL: TestA/sub (0.00s)
        a_test.go:9: boom
    --- FAIL: TestA/sub (0.00s)
        a_test.go:9: boom again
--- FAIL: TestB (0.00s)
    b_test.go:3: no
    b_test.go:7: second location is ignored
`
	want := []FailedTest{
		{Name: "TestA"},
		{Name: "TestA/sub", File: "a_test.go", Line: 9},
		{Name: "TestB", File: "b_test.go", Line: 3},
	}
	assertFailedTests(t, log, want)
}

func TestFailedTestsGoSeveralCRLF(t *testing.T) {
	t.Parallel()
	log := "--- FAIL: TestOne (0.00s)\r\n    one_test.go:1: x\r\n--- FAIL: TestTwo (0.00s)\r\n"
	want := []FailedTest{{Name: "TestOne", File: "one_test.go", Line: 1}, {Name: "TestTwo"}}
	assertFailedTests(t, log, want)
}

func TestFailedTestsCapsCount(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for i := 0; i < 25; i++ {
		b.WriteString("--- FAIL: TestMany")
		b.WriteString(strings.Repeat("x", i))
		b.WriteString(" (0.00s)\n")
	}
	got := FailedTests(b.String())
	if len(got) != failedTestsMax {
		t.Fatalf("got %d tests, want %d", len(got), failedTestsMax)
	}
	if got[0].Name != "TestMany" || got[19].Name != "TestMany"+strings.Repeat("x", 19) {
		t.Errorf("order not kept: first %q, last %q", got[0].Name, got[19].Name)
	}
}

func TestFailedTestsOversizedLog(t *testing.T) {
	t.Parallel()
	filler := strings.Repeat("noise\n", failedTestsMaxBytes/6+1)
	// A failure after the first MiB is not read.
	late := filler + "--- FAIL: TestLate (0.00s)\n"
	if got := FailedTests(late); len(got) != 0 {
		t.Errorf("failure past the read cap was returned: %+v", got)
	}
	// A failure inside the first MiB is still returned.
	early := "--- FAIL: TestEarly (0.00s)\n" + filler
	if got := FailedTests(early); len(got) != 1 || got[0].Name != "TestEarly" {
		t.Errorf("FailedTests = %+v, want TestEarly", got)
	}
}

func TestFailedTestsPytest(t *testing.T) {
	t.Parallel()
	log := `============================ FAILURES ============================
tests/test_a.py:12: AssertionError
=========================== short test summary info ===========================
FAILED tests/test_a.py::test_parse - AssertionError: assert 1 == 2
FAILED tests/test_b.py::TestClass::test_more - KeyError: 'x'
`
	want := []FailedTest{
		{Name: "test_parse", File: "tests/test_a.py"},
		{Name: "TestClass::test_more", File: "tests/test_b.py"},
	}
	assertFailedTests(t, log, want)
}

func TestFailedTestsJest(t *testing.T) {
	t.Parallel()
	log := ` PASS  src/ok.test.js
 FAIL  src/usage.test.js
  ● Console

    console.log
      hello

  ● usage › keeps waiting values

    expect(received).toBe(expected)

      at Object.<anonymous> (src/usage.test.js:18:5)

  ● usage › second one
`
	want := []FailedTest{
		{Name: "usage › keeps waiting values", File: "src/usage.test.js", Line: 18},
		{Name: "usage › second one"},
	}
	assertFailedTests(t, log, want)
}

func TestFailedTestsGoVerbose(t *testing.T) {
	t.Parallel()
	// With -v a test's log comes before its "--- FAIL:" line.
	log := `=== RUN   TestOK
--- PASS: TestOK (0.00s)
=== RUN   TestBad
    bad_test.go:5: first
    bad_test.go:8: last
--- FAIL: TestBad (0.00s)
=== RUN   TestSkipped
--- SKIP: TestSkipped (0.00s)
`
	want := []FailedTest{{Name: "TestBad", File: "bad_test.go", Line: 5}}
	assertFailedTests(t, log, want)
}
