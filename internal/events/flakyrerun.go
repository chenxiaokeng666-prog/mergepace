package events

import (
	"strings"
	"unicode/utf8"
)

// FlakyRerunTestMax is the most characters of the reported test a
// PRFlakyRerun event keeps.
const FlakyRerunTestMax = 200

// FlakyRerunDetail is the Detail of a PRFlakyRerun event: the head commit
// cut to 12 characters, a space, and test, the test the builder named, on
// one line and cut to FlakyRerunTestMax characters.
func FlakyRerunDetail(head, test string) string {
	if len(head) > 12 {
		head = head[:12]
	}
	test = strings.Join(strings.Fields(test), " ")
	if utf8.RuneCountInString(test) > FlakyRerunTestMax {
		test = string([]rune(test)[:FlakyRerunTestMax])
	}
	return strings.ToLower(head) + " " + test
}

// ParseFlakyRerun splits a PRFlakyRerun event's Detail into its head
// commit (12 characters) and the test the builder named.
func ParseFlakyRerun(detail string) (head, test string) {
	head, test, _ = strings.Cut(detail, " ")
	return head, test
}
