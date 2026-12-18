package main

import (
	"strings"
	"testing"
	"time"
)

func TestRun(t *testing.T) {
	t.Parallel()
	const (
		fast   = `{"Action":"pass","Package":"x/web","Test":"TestFast","Elapsed":1}`
		slow   = `{"Action":"pass","Package":"x/sim","Test":"TestSlow","Elapsed":30}`
		sub    = `{"Action":"pass","Package":"x/web","Test":"TestFast/sub","Elapsed":30}`
		pkg    = `{"Action":"pass","Package":"x/web","Elapsed":90}`
		out    = `{"Action":"output","Package":"x/web","Test":"TestFast","Output":"ok here\n"}`
		failed = `{"Action":"fail","Package":"x/web","Test":"TestBad","Elapsed":1}`
		// A package from Go's test cache replays its tests' old times (#6626).
		simCached = `{"Action":"output","Package":"x/sim","Output":"ok  \tx/sim\t(cached)\n"}`
	)
	cases := []struct {
		name  string
		in    string
		allow allowList
		code  int
		has   string
	}{
		{"fast", strings.Join([]string{out, fast, sub, pkg}, "\n"), nil, 0, "ok here"},
		{"slow", slow, nil, 1, "sim.TestSlow took 30s (budget 20s)"},
		{"allowed", slow, allowList{"sim.TestSlow": time.Minute}, 0, ""},
		{"failed", failed, nil, 1, ""},
		{"cached package", strings.Join([]string{slow, simCached}, "\n"), nil, 0, "(cached)"},
		{"cached package, another one slow", strings.Join([]string{slow, simCached, `{"Action":"pass","Package":"x/web","Test":"TestSlowWeb","Elapsed":30}`}, "\n"), nil, 1, "web.TestSlowWeb took 30s"},
		{"plain lines", "# x/web\nweb.go:1: syntax error", nil, 0, "syntax error"},
	}
	for _, c := range cases {
		var b strings.Builder
		code := run(strings.NewReader(c.in), &b, 20*time.Second, c.allow)
		if code != c.code || !strings.Contains(b.String(), c.has) {
			t.Errorf("%s: %d %q", c.name, code, b.String())
		}
	}
}
