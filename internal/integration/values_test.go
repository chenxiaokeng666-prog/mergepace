package integration

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func fakeSpec() Spec {
	return Spec{
		Name: "fake", Title: "Fake", Area: AreaTaskSource, Docs: "docs/fake.md",
		Options: []Option{
			{Key: "url", Label: "Address", Kind: OptionURL},
			{Key: "team", Label: "Team", Kind: OptionText, Validate: func(v string) error {
				if strings.ContainsRune(v, ' ') {
					return errors.New("a team has no spaces")
				}
				return nil
			}},
			{Key: "state", Label: "State", Kind: OptionChoice, Choices: []string{"open", "all"}, Default: "open"},
			{Key: "max", Label: "Most", Kind: OptionNumber},
		},
		Scope:   []Option{{Key: "teams", Label: "Teams", Kind: OptionList}},
		Reaches: func(Request) (Reach, bool) { return Reach{}, false },
		Secrets: []SecretSpec{{Key: "token", Label: "Token"}},
	}
}

func TestCheckOptions(t *testing.T) {
	t.Parallel()
	s := fakeSpec()
	got, err := s.CheckOptions(map[string]string{"url": " https://x.example/a ", "team": "ABC", "max": "10"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"url": "https://x.example/a", "team": "ABC", "state": "open", "max": "10"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v (defaults filled, spaces trimmed)", got, want)
	}
	for _, c := range []struct {
		given map[string]string
		want  string
	}{
		{map[string]string{"teem": "x"}, `Fake has no option named "teem". Its options are: url, team, state, max.`},
		{map[string]string{"url": "http://x.example"}, "Address: give a full https:// address"},
		{map[string]string{"url": "https://u:p@x.example"}, "Address: give a full https:// address"},
		{map[string]string{"team": "A B"}, "Team: a team has no spaces"},
		{map[string]string{"team": "A​B"}, "Team: it holds a control or invisible character"},
		{map[string]string{"team": "A\nB"}, "Team: it holds a control"},
		{map[string]string{"state": "closed"}, "State: pick one of: open, all"},
		{map[string]string{"max": "ten"}, "Most: it must be a number"},
		{map[string]string{"team": strings.Repeat("a", MaxValue+1)}, "Team: it is longer than"},
	} {
		if _, err := s.CheckOptions(c.given); err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("CheckOptions(%q) = %v, want an error starting %q", c.given, err, c.want)
		}
	}
	if _, err := (Spec{Title: "Bare"}).CheckOptions(map[string]string{"a": "b"}); err == nil || !strings.Contains(err.Error(), "Bare has no options.") {
		t.Errorf("a Spec without options: %v", err)
	}
}

func TestCheckScope(t *testing.T) {
	t.Parallel()
	s := fakeSpec()
	got, err := s.CheckScope(map[string]string{"teams": " ABC \r\n\nDEF\n"})
	if err != nil || got["teams"] != "ABC\nDEF" {
		t.Fatalf("got %q, %v; want one entry per line", got, err)
	}
	if _, err := s.CheckScope(map[string]string{"url": "https://x.example"}); err == nil {
		t.Error("an option that isn't a scope option was taken as one")
	}
	if _, err := s.CheckOptions(map[string]string{"teams": "ABC"}); err == nil {
		t.Error("a scope option was taken as an option")
	}
	many := strings.Repeat("T\n", MaxScopeEntries+1)
	if _, err := s.CheckScope(map[string]string{"teams": many}); err == nil {
		t.Errorf("a scope of %d entries was taken", MaxScopeEntries+1)
	}
	s.Scope = append(s.Scope, Option{Key: "space", Label: "Space", Kind: OptionText})
	if _, err := s.CheckScope(map[string]string{"teams": strings.Repeat("T\n", MaxScopeEntries), "space": "S"}); err == nil {
		t.Error("the scope's entries weren't counted across its options")
	}
}

func TestSpecCheckScopeKeys(t *testing.T) {
	t.Parallel()
	s := fakeSpec()
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	s.Scope = append(s.Scope, Option{Key: "team", Label: "Team", Kind: OptionText})
	if err := s.Check(); err == nil || !strings.Contains(err.Error(), `"team" is used twice`) {
		t.Errorf("a scope key that is also an option key: %v", err)
	}
}

type fakeConn struct{ spec Spec }

func (f fakeConn) Name() string { return f.spec.Name }
func (f fakeConn) Spec() Spec   { return f.spec }
func (f fakeConn) Test(context.Context, Connection) (string, error) {
	return "", nil
}

func TestRegisterConnectableChecksSpec(t *testing.T) {
	t.Parallel()
	var r Registry[Connectable]
	RegisterConnectableIn(&r, fakeConn{fakeSpec()})
	if _, ok := r.Lookup("fake"); !ok {
		t.Fatal("not registered")
	}
	bad := fakeSpec()
	bad.Title = ""
	for _, c := range []Connectable{fakeConn{bad}, renamed{fakeConn{fakeSpec()}}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%T registered", c)
				}
			}()
			var r Registry[Connectable]
			RegisterConnectableIn(&r, c)
		}()
	}
}

type renamed struct{ fakeConn }

func (renamed) Name() string { return "other" }

func TestConnectionHidesSecrets(t *testing.T) {
	t.Parallel()
	c := Connection{Secrets: map[string]string{"token": "s3cr3t-value"}}
	var b strings.Builder
	slog.New(slog.NewTextHandler(&b, nil)).Info("x", "c", c)
	for _, s := range []string{fmt.Sprint(c), fmt.Sprintf("%v %+v %#v %s", c, c, c, c), b.String()} {
		if strings.Contains(s, "s3cr3t") {
			t.Errorf("a secret shows: %s", s)
		}
	}
}
