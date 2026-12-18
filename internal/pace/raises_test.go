package pace

import "testing"

func TestRaises(t *testing.T) {
	t.Parallel()
	if !Raises("pull requests are merging on time, so one more agent can work") {
		t.Error("a reason that lets one more agent work isn't a raise")
	}
	if Raises("pull requests are merging a bit slower than the target, so the number of agents stays the same") {
		t.Error("a reason that keeps the number is a raise")
	}
}
