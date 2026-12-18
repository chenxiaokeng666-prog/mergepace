package main

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/launcher/label"
)

type fakeLabeler struct {
	err    error
	issue  int
	label_ string
}

func (f *fakeLabeler) AddIssueLabel(_ context.Context, owner, name string, number int, l string) error {
	if owner != "acme" || name != "app" {
		return errors.New("wrong repository")
	}
	f.issue, f.label_ = number, l
	return f.err
}

// A refused label write (403, 404) is label.ErrNoAccess, so the launcher
// is marked broken; any other failure stays an ordinary error.
func TestLabelHostAddLabel(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		err      error
		noAccess bool
		fails    bool
	}{
		"added":         {},
		"no permission": {err: &github.Error{Status: http.StatusForbidden}, noAccess: true, fails: true},
		"not found":     {err: &github.Error{Status: http.StatusNotFound}, noAccess: true, fails: true},
		"server error":  {err: &github.Error{Status: http.StatusBadGateway}, fails: true},
	} {
		f := &fakeLabeler{err: c.err}
		err := labelHost{gh: f}.AddLabel(context.Background(), "acme/app", 7, "jules")
		if (err != nil) != c.fails || errors.Is(err, label.ErrNoAccess) != c.noAccess {
			t.Errorf("%s: got %v", name, err)
		}
		if f.issue != 7 || f.label_ != "jules" {
			t.Errorf("%s: labelled %d with %q", name, f.issue, f.label_)
		}
	}
}

// Only label launchers' labels are counted as taken, with each one's own
// label.
func TestLauncherLabels(t *testing.T) {
	t.Parallel()
	list := func(repo string) []launcher.Launcher {
		return []launcher.Launcher{
			{Kind: "webhook", URL: "https://hooks.example.com/start"},
			{Kind: launcher.KindIssueLabel, URL: "jules"},
			{Kind: launcher.KindIssueLabel, URL: "other", Paused: true},
		}
	}
	if got := launcherLabels(list)("acme/app"); !reflect.DeepEqual(got, []string{"jules", "other"}) {
		t.Fatalf("labels = %v", got)
	}
}

// The kind is registered, and it needs no URL or secret.
func TestLabelKindRegistered(t *testing.T) {
	t.Parallel()
	k, ok := launcher.KindFor(launcher.KindIssueLabel)
	if !ok || k.PastedSecret() {
		t.Fatalf("issue_label registered = %v", ok)
	}
	if _, ok := k.(launcher.LabelKind); !ok {
		t.Fatal("issue_label isn't a LabelKind")
	}
}
