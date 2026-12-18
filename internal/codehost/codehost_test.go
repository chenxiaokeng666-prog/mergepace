package codehost

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/mergepace/mergepace/internal/integration"
)

type fakeHost struct {
	asks             []Ask
	access           Access
	asksErr, accErr  error
	asksN, accessesN int
}

func (f *fakeHost) Name() string { return "fake" }
func (f *fakeHost) Spec() integration.Spec {
	return integration.Spec{Name: "fake", Title: "Fake", Area: integration.AreaCodeHost, Docs: "docs/fake.md"}
}
func (f *fakeHost) Asks(context.Context) ([]Ask, error) { f.asksN++; return f.asks, f.asksErr }
func (f *fakeHost) Access(context.Context, string) (Access, error) {
	f.accessesN++
	return f.access, f.accErr
}

var (
	labels = Ask{Need: Labels, Title: "Let Mergepace manage labels", Button: "Allow labels", Permission: "Issues, read and write"}
	status = Ask{Need: StatusIssue, Title: "Let Mergepace keep a status issue", Button: "Allow the status issue", Permission: "Issues, read and write"}
	ci     = Ask{Need: CIAgents, Title: "Let Mergepace start agents in CI", Button: "Allow CI agents", Permission: "Actions, read and write"}
)

func TestPlan(t *testing.T) {
	const url = "https://host.example/install/1"
	tests := []struct {
		name  string
		host  *fakeHost
		needs []Need
		want  Trip
	}{
		{"all allowed: nothing to ask, and the asks aren't read",
			&fakeHost{asks: []Ask{labels}, access: Access{Allowed: map[Need]bool{Labels: true}, URL: url}},
			[]Need{Labels}, Trip{}},
		{"one missing: asked, at the install's page",
			&fakeHost{asks: []Ask{labels, status, ci}, access: Access{Allowed: map[Need]bool{}, URL: url}},
			[]Need{Labels}, Trip{Ask: []Ask{labels}, Link: url}},
		{"two needs of one permission, and another: one trip, one ask per permission, the host's order",
			&fakeHost{asks: []Ask{labels, status, ci}, access: Access{Allowed: map[Need]bool{}, URL: url}},
			[]Need{CIAgents, StatusIssue, Labels, Labels}, Trip{Ask: []Ask{labels, ci}, Link: url}},
		{"the host can't ask for it: by hand",
			&fakeHost{asks: []Ask{ci}, access: Access{Allowed: map[Need]bool{}, URL: url}},
			[]Need{Labels, CIAgents}, Trip{Ask: []Ask{ci}, Link: url, Cannot: []Need{Labels}}},
		{"nowhere to accept it: by hand",
			&fakeHost{asks: []Ask{labels}, access: Access{Allowed: map[Need]bool{}}},
			[]Need{Labels}, Trip{Cannot: []Need{Labels}}},
		{"access unread: nothing decided",
			&fakeHost{asks: []Ask{labels}, accErr: errors.New("down")},
			[]Need{Labels}, Trip{Unread: true}},
		{"asks unread: nothing decided",
			&fakeHost{asksErr: errors.New("down"), access: Access{Allowed: map[Need]bool{}, URL: url}},
			[]Need{Labels}, Trip{Unread: true}},
		{"no needs", &fakeHost{}, nil, Trip{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Plan(context.Background(), tc.host, "acme/app", tc.needs...)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v\nwant %+v", got, tc.want)
			}
			if got.Ready() != (tc.want.Ask == nil && tc.want.Cannot == nil && !tc.want.Unread) {
				t.Fatalf("Ready() = %v", got.Ready())
			}
		})
	}
	if h := (&fakeHost{access: Access{Allowed: map[Need]bool{Labels: true}}}); Plan(context.Background(), h, "a/b", Labels).Ready() && h.asksN != 0 {
		t.Fatal("asks read though nothing was missing")
	}
}

func TestPlanWithoutHost(t *testing.T) {
	if got := Plan(context.Background(), nil, "acme/app", Labels); !got.Unread || got.Ready() {
		t.Fatalf("got %+v", got)
	}
}

func TestPlanNeverTakesAnUnreadNeedAsAllowed(t *testing.T) {
	// A need the host doesn't mention is not allowed.
	h := &fakeHost{asks: []Ask{labels}, access: Access{Allowed: map[Need]bool{CIAgents: true}, URL: "https://h.example/i"}}
	if got := Plan(context.Background(), h, "acme/app", Labels); got.Ready() || len(got.Ask) != 1 {
		t.Fatalf("got %+v", got)
	}
}

type recheckHost struct {
	fakeHost
	rechecked []string
}

func (h *recheckHost) Recheck(repo string) { h.rechecked = append(h.rechecked, repo) }

func TestRecheck(t *testing.T) {
	h := &recheckHost{}
	Recheck(h, "acme/app")
	if !reflect.DeepEqual(h.rechecked, []string{"acme/app"}) {
		t.Fatalf("rechecked %q", h.rechecked)
	}
	// A host that caches nothing, or none: nothing to do.
	Recheck(&fakeHost{}, "acme/app")
	Recheck(nil, "acme/app")
}

type billingHost struct {
	fakeHost
	owner string
}

func (h *billingHost) Billing(owner string) []Link {
	h.owner = owner
	return []Link{{Text: "Upgrade", URL: "https://host.example/" + owner + "/billing"}}
}

func (h *billingHost) Plan() string { return " Plan X " }

func TestBilling(t *testing.T) {
	h := &billingHost{}
	if got := Billing(h, "acme"); !reflect.DeepEqual(got, []Link{{Text: "Upgrade", URL: "https://host.example/acme/billing"}}) || h.owner != "acme" {
		t.Fatalf("Billing = %v (asked for %q)", got, h.owner)
	}
	// A host with no plans to change, none, or no owner: no link.
	if got := Billing(&fakeHost{}, "acme"); got != nil {
		t.Fatalf("a host without billing: %v", got)
	}
	if got := Billing(nil, "acme"); got != nil {
		t.Fatalf("no host: %v", got)
	}
	if got := Billing(&billingHost{}, ""); got != nil {
		t.Fatalf("no owner: %v", got)
	}
}

func TestPlanNeeded(t *testing.T) {
	if got := PlanNeeded(&billingHost{}); got != "Plan X" {
		t.Fatalf("PlanNeeded = %q", got)
	}
	// A host with no plans, or none: the page keeps its plain words.
	if got := PlanNeeded(&fakeHost{}); got != "" {
		t.Fatalf("a host without billing: %q", got)
	}
	if got := PlanNeeded(nil); got != "" {
		t.Fatalf("no host: %q", got)
	}
}

// offerHost is a host that offers one file through an optional interface.
type offerHost struct {
	fakeHost
	path, content string
}

type starterHost struct{ offerHost }

func (h *starterHost) StarterTestRun() (string, string, bool) { return h.path, h.content, true }

type firstStepHost struct{ offerHost }

func (h *firstStepHost) LightFirstStep() (string, string, bool) { return h.path, h.content, true }

// checkOffer: the host's file comes through; a host with none, an empty
// offer, or no host offers nothing (the guide link stays).
func checkOffer(t *testing.T, get func(any) (string, string, bool), full, empty, none any) {
	t.Helper()
	p, c, ok := get(full)
	if !ok || p != "ci/x.yml" || c != "run" {
		t.Fatalf("offer = %q %q %v", p, c, ok)
	}
	for name, h := range map[string]any{"none": none, "empty": empty, "nil": nil} {
		if _, _, ok := get(h); ok {
			t.Errorf("%s: a file was offered", name)
		}
	}
}

func TestStarterTestRun(t *testing.T) {
	t.Parallel()
	checkOffer(t, StarterTestRun,
		&starterHost{offerHost{path: "ci/x.yml", content: "run"}}, &starterHost{}, &fakeHost{})
}

func TestLightFirstStep(t *testing.T) {
	t.Parallel()
	checkOffer(t, LightFirstStep,
		&firstStepHost{offerHost{path: "ci/x.yml", content: "run"}}, &firstStepHost{}, &fakeHost{})
}

func TestUnknownCheckStateFailsClosed(t *testing.T) {
	t.Parallel()
	for state, want := range map[CheckState]CheckState{
		CheckPass: CheckPass, CheckPending: CheckPending, CheckFail: CheckFail, CheckNeutral: CheckNeutral,
		"": CheckFail, "success": CheckFail,
	} {
		if got := (Check{State: state, Title: "t"}).Valid(); got.State != want || got.Title != "t" {
			t.Errorf("Valid(%q) = %+v, want state %q", state, got, want)
		}
	}
}
