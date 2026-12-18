package pace

import "strings"

// Raises reports whether reason (a Decision's Reason) says one more agent
// can work, as opposed to a reason that holds the number down or keeps it.
func Raises(reason string) bool {
	return strings.HasSuffix(reason, oneMore)
}
