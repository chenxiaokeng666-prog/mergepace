package route

import (
	"reflect"
	"testing"
)

func TestParseCausedBy(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body string
		want       []int
	}{
		{"colon", "Broken.\n\nCaused by: #41\n", []int{41}},
		{"no colon", "Caused by #41", []int{41}},
		{"lower case", "- caused by: #41", []int{41}},
		{"two numbers", "Caused by: #41, #42 and #43", []int{41, 42, 43}},
		{"two lines, repeat", "Caused by: #41\nCaused by #41 #7", []int{41, 7}},
		{"bold and windows lines", "**Caused by:** #41\r\nmore", []int{41}},
		{"stops at a word", "Caused by: #41 in the merge, #50", []int{41}},
		{"not a line of its own", "this was Caused by: #41", nil},
		{"other repository", "Caused by: acme/app#41", nil},
		{"no number", "Caused by: the merge", nil},
		{"too many", "Caused by: #1 #2 #3 #4 #5 #6 #7", []int{1, 2, 3, 4, 5}},
		{"none", "", nil},
	}
	for _, c := range cases {
		if got := ParseCausedBy(c.body); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ParseCausedBy = %v, want %v", c.name, got, c.want)
		}
	}
}
