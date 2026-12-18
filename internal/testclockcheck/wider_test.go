package testclockcheck

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// TestWiderGuard writes each pattern of #6507 fresh and checks the guard
// flags it, and that the allowed forms pass.
func TestWiderGuard(t *testing.T) {
	t.Parallel()
	const src = `package p

import (
	"net/http"
	"testing"
	"time"
)

func TestFieldWait(t *testing.T) {
	app.rulesWait = 50 * time.Millisecond
}

func TestClientLimit(t *testing.T) {
	c := http.Client{Timeout: time.Second}
	_ = c
}

func TestSettingLimit(t *testing.T) {
	var pollEvery = 2 * time.Second
	_ = pollEvery
}

func helper() {
	time.Sleep(10 * time.Millisecond)
	<-time.After(time.Second)
	time.NewTimer(time.Second)
	time.Tick(time.Second)
	time.NewTicker(time.Second)
}

func TestFine(t *testing.T) {
	app.rulesWait = pageWait(x)
	app.rulesWait = time.Minute
	c := http.Client{Timeout: 0}
	_, _ = c, retryLimit
	var maxLimit = 3
	_ = maxLimit
	<-time.After(time.Minute)
}
`
	got, err := scanSource("p/p_test.go", src)
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, g := range got {
		count[g.Func]++
	}
	want := map[string]int{"TestFieldWait": 1, "TestClientLimit": 1, "TestSettingLimit": 1, "helper": 5}
	for fn, n := range want {
		if count[fn] != n {
			t.Errorf("%s: %d findings, want %d (%v)", fn, count[fn], n, got)
		}
	}
	if count["TestFine"] != 0 {
		t.Errorf("TestFine flagged: %v", got)
	}
}

func parseFiles(t *testing.T, srcs map[string]string) []parsedFile {
	t.Helper()
	fset := token.NewFileSet()
	var out []parsedFile
	for name, src := range srcs {
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, parsedFile{name, f})
	}
	return out
}

func TestSwapRule(t *testing.T) {
	t.Parallel()
	files := parseFiles(t, map[string]string{
		"p/a.go": "package p\nvar sleepFor = 1\nvar cache int\n",
		"p/a_test.go": `package p

import "testing"

func TestSwapsParallel(t *testing.T) {
	t.Parallel()
	sleepFor = 2
}

func TestSwapsNoRestore(t *testing.T) {
	cache = 3
}

func TestSwapsAndRestores(t *testing.T) {
	old := cache
	cache = 3
	t.Cleanup(func() { cache = old })
}

func TestLocalShadow(t *testing.T) {
	t.Parallel()
	sleepFor := 5
	sleepFor = 6
	_ = sleepFor
}

func TestReadsOnly(t *testing.T) {
	t.Parallel()
	_ = cache
}
`})
	got := scanSwaps(files)
	var lines []string
	for _, g := range got {
		lines = append(lines, g.Func)
	}
	if strings.Join(lines, ",") != "TestSwapsParallel,TestSwapsNoRestore" {
		t.Fatalf("flagged %v: %v", lines, got)
	}
	if !strings.Contains(got[0].What, "parallel") || !strings.Contains(got[1].What, "t.Cleanup") {
		t.Fatalf("messages: %v", got)
	}
}
