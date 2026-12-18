package match

import "testing"

func TestStandingOf(t *testing.T) {
	t.Parallel()
	for a, want := range map[string]Standing{
		"OWNER": Listed, "member": Listed, " COLLABORATOR ": Listed,
		"CONTRIBUTOR": Contributor,
		"":            Unknown, "  ": Unknown, "SOMETHING_NEW": Unknown,
		"NONE": Outsider, "FIRST_TIMER": Outsider, "FIRST_TIME_CONTRIBUTOR": Outsider, "mannequin": Outsider,
	} {
		if got := StandingOf(a); got != want {
			t.Errorf("StandingOf(%q) = %d, want %d", a, got, want)
		}
	}
	if !(Listed < Contributor && Contributor < Unknown && Unknown < Outsider) {
		t.Error("the lookup order changed")
	}
}
