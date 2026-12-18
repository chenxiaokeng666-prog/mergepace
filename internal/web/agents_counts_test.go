package web

import "testing"

func TestTeamCardCountsRunsNotAccounts(t *testing.T) {
	t.Parallel()
	d := pageData{AgentRows: []agentRow{
		{Name: "octo/a", Status: statusWorking, Runs: 3},
		{Name: "octo/b", Status: statusWorking},
		{Name: "octo/c", Status: statusWaiting},
	}}
	if got, want := d.TeamCard().Counts, "4 working, 1 waiting"; got != want {
		t.Errorf("Counts = %q, want %q", got, want)
	}
}

func TestRoleNeedText(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		n    roleNeed
		want string
	}{
		{roleNeed{Need: 4, Have: 3}, "3 working; 1 more would help"},
		{roleNeed{Need: 3, Have: 3}, "3 working; enough for now"},
		{roleNeed{Need: 1, Have: 2}, "2 working; enough for now"},
		{roleNeed{Need: 2}, "none working; 2 more would help"},
	} {
		if got := roleNeedText(c.n); got != c.want {
			t.Errorf("%+v = %q, want %q", c.n, got, c.want)
		}
	}
}
