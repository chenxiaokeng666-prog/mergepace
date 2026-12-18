package match

import (
	"strings"
	"testing"
	"time"
)

func TestGlob(t *testing.T) {
	cases := []struct {
		pat, path string
		want      bool
	}{
		{"api/openapi.yaml", "api/openapi.yaml", true},
		{"api/openapi.yaml", "api/other.yaml", false},
		{"**/*.gen.ts", "packages/api-client/src/schema.gen.ts", true},
		{"**/*.gen.ts", "schema.gen.ts", true},
		{"**/*.gen.ts", "schema.ts", false},
		{"migrations/**", "migrations/0001_init.sql", true},
		{"migrations/**", "migrations", true},
		{"migrations/**", "backend/migrations/x.sql", false},
		{"**/migrations/**", "backend/migrations/x.sql", true},
		{"backend/*/server.go", "backend/internal/server.go", true},
		{"backend/*/server.go", "backend/internal/server/server.go", false},
	}
	for _, c := range cases {
		if got := Glob(c.pat, c.path); got != c.want {
			t.Errorf("Glob(%q, %q) = %v, want %v", c.pat, c.path, got, c.want)
		}
	}
}

func TestGlobIsFastOnHostilePatterns(t *testing.T) {
	pat := strings.Repeat("**/", 40) + "zz"
	p := strings.Repeat("a/", 60) + "b"
	start := time.Now()
	if Glob(pat, p) {
		t.Fatal("should not match")
	}
	pat2 := strings.Repeat("*/**/", 30) + "zz"
	if Glob(pat2, p) {
		t.Fatal("should not match")
	}
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("took %v; matching must stay fast", d)
	}
}
