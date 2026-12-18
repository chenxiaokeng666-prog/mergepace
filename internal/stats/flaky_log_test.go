package stats

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/events"
)

func TestFailedTestsFromLog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		log  string
		want []events.FailedTest
	}{
		{"none", "ok  \texample.com/x/y\t0.1s\nPASS\n", nil},
		{"empty", "", nil},
		{"one go", "=== RUN   TestA\n--- FAIL: TestA (0.00s)\n    a_test.go:42: got 1, want 2\nFAIL\n",
			[]events.FailedTest{{Name: "TestA", Path: "a_test.go"}}},
		{"several go, subtests under the parent, repeats once",
			"--- FAIL: TestA (0.00s)\n    --- FAIL: TestA/sub (0.00s)\n        internal/web/a_test.go:7: x\n--- FAIL: TestB (1.00s)\n    b_test.go:9: y\n--- FAIL: TestA (0.00s)\n",
			[]events.FailedTest{{Name: "TestA", Path: "internal/web/a_test.go"}, {Name: "TestB", Path: "b_test.go"}}},
		{"pytest", "FAILED tests/test_x.py::test_one - assert 1 == 2\n",
			[]events.FailedTest{{Name: "test_one", Path: "tests/test_x.py"}}},
		{"jest", "FAIL  src/a.test.js\n  ● Suite › does it\n",
			[]events.FailedTest{{Name: "Suite › does it", Path: "src/a.test.js"}}},
		{"unsafe file dropped", "--- FAIL: TestA (0s)\n    ../x_test.go:1: y\n", []events.FailedTest{{Name: "TestA"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := FailedTestsFromLog(strings.Split(tc.log, "\n"))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestFailedTestsFromLogCapped(t *testing.T) {
	t.Parallel()
	var lines []string
	for i := range 50 {
		lines = append(lines, "--- FAIL: TestN"+string(rune('A'+i%26))+string(rune('a'+i/26))+" (0s)")
	}
	if got := FailedTestsFromLog(lines); len(got) != FlakyLogMaxTests {
		t.Errorf("got %d tests, want %d", len(got), FlakyLogMaxTests)
	}
}
