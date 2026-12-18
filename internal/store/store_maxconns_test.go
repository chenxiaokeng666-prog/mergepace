package store

import "testing"

func TestMaxConns(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]int32{"": 4, "abc": 4, "0": 4, "101": 4, "8": 8, " 12 ": 12} {
		if got := maxConns(in); got != want {
			t.Errorf("maxConns(%q) = %d, want %d", in, got, want)
		}
	}
}
