package integrationtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/integration"
)

// A small reading integration (a JSON GET with a token, retried by the
// client) passes the kit: the kit works for integrations that wait out a
// rate limit themselves, not only for launchers.
func TestKitOnAReader(t *testing.T) {
	spec := integration.Spec{
		Name: "kit_reader", Title: "Kit reader", Area: integration.AreaTaskSource, Docs: "docs/integrations.md",
		Options: []integration.Option{{Key: "url", Label: "Address", Kind: integration.OptionURL, Validate: func(v string) error {
			u, err := url.Parse(v)
			if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Hostname() == "127.0.0.1" || u.Hostname() == "10.0.0.1" || u.Hostname() == "::1" {
				return errors.New("give a public https:// address")
			}
			for _, r := range v {
				if r == ' ' || r < 0x20 {
					return errors.New("one line, no spaces")
				}
			}
			return nil
		}}},
		// Its scope: the kit checks a connection whose scope holds
		// nothing sends nothing.
		Scope: []integration.Option{{Key: "teams", Label: "Teams", Kind: integration.OptionList}},
		Reaches: func(integration.Request) (integration.Reach, bool) {
			return integration.Reach{Key: "teams", Entry: "T1"}, true
		},
		Secrets: []integration.SecretSpec{{Key: "token", Label: "Token"}},
	}
	Run(t, spec, func(t *testing.T, f *Fake) Call {
		f.Answer = func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"items":[1,2]}`)) }
		return func(ctx context.Context) (string, error) {
			var out struct{ Items []int }
			_, err := f.Client.JSON(ctx, integration.Request{URL: f.URL + "/items?m=" + f.Marker, Header: http.Header{"Authorization": {"Bearer " + f.Secret}}}, nil, &out)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("%d items", len(out.Items)), nil
		}
	})
}

// A call that isn't Idempotent is sent exactly once, whatever the answer;
// a read is tried again.
func TestNonIdempotentCallIsSentOnce(t *testing.T) {
	spec := integration.Spec{Name: "kit_once", Title: "Kit once"}
	for _, c := range []struct {
		name   string
		req    integration.Request
		atMost int // 0: more than one is expected
	}{
		{"POST", integration.Request{Method: http.MethodPost, Body: []byte("{}")}, 1},
		{"POST marked Idempotent", integration.Request{Method: http.MethodPost, Body: []byte("{}"), Idempotent: true}, 0},
		{"GET", integration.Request{}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _, _ := start(t, spec, false)
			f.srv.set(modeDown)
			c.req.URL = f.URL + "/x?m=" + f.Marker
			_, err := f.Client.Do(context.Background(), c.req)
			if err != nil {
				t.Fatalf("a 503 is an answer, not an error: %v", err)
			}
			n, _ := f.srv.count()
			if c.atMost == 1 && n != 1 {
				t.Errorf("a call that isn't Idempotent sent %d requests, want exactly 1", n)
			}
			if c.atMost == 0 && n < 2 {
				t.Errorf("a retryable call sent %d requests, want more than 1", n)
			}
		})
	}
}

// The kit checks the scope options as it checks the options.
func TestKitChecksScopeOptions(t *testing.T) {
	t.Parallel()
	spec := integration.Spec{Name: "fake", Title: "Fake", Area: integration.AreaTaskSource, Docs: "docs/fake.md",
		Scope: []integration.Option{
			{Key: "site", Label: "Site", Kind: integration.OptionURL},
			{Key: "state", Label: "State", Kind: integration.OptionChoice, Choices: []string{"open"}, Default: "all"},
		}}
	got := optionProblems(spec)
	if len(got) != 2 || !strings.Contains(got[0], `"site" has no Validate`) || !strings.Contains(got[1], `"state" has the default "all"`) {
		t.Errorf("problems = %q, want the scope URL without Validate and the scope choice's bad default", got)
	}
}

// The kit checks that a launcher's steps lead through its whole setup:
// every option and pasted secret filled, every made secret shown once, and
// one test, last.
func TestKitChecksLauncherSteps(t *testing.T) {
	t.Parallel()
	test := &integration.TestTexts{Testing: "Testing…", Connected: "Connected", Failed: "Failed", NoCallBack: "No call-back"}
	base := func() integration.Spec {
		return integration.Spec{Name: "fake", Title: "Fake", Area: integration.AreaLauncher, Docs: "docs/fake.md",
			Options: []integration.Option{{Key: "url", Label: "Address", Kind: integration.OptionText}},
			Secrets: []integration.SecretSpec{{Key: "token", Label: "Token"}, {Key: "signing", Label: "Signing", Made: true}},
			Steps: []integration.Step{
				{Title: "Paste", Fills: []string{"url", "token"}},
				{Title: "The secret", ShowsOnce: "signing"},
				{Title: "Test", Test: test},
			}}
	}
	if got := stepProblems(base()); len(got) != 0 {
		t.Fatalf("a full set of steps: %q", got)
	}
	for name, c := range map[string]struct {
		steps []integration.Step
		want  string
	}{
		"option not filled": {[]integration.Step{{Title: "Paste", Fills: []string{"token"}}, {Title: "S", ShowsOnce: "signing"}, {Title: "Test", Test: test}}, `no step fills the option "url"`},
		"secret not pasted": {[]integration.Step{{Title: "Paste", Fills: []string{"url"}}, {Title: "S", ShowsOnce: "signing"}, {Title: "Test", Test: test}}, `paste the secret "token"`},
		"made not shown":    {[]integration.Step{{Title: "Paste", Fills: []string{"url", "token"}}, {Title: "Test", Test: test}}, `shows the secret "signing" once`},
		"no test":           {[]integration.Step{{Title: "Paste", Fills: []string{"url", "token"}}, {Title: "S", ShowsOnce: "signing"}}, "0 steps test"},
		"test not last":     {[]integration.Step{{Title: "Test", Test: test}, {Title: "Paste", Fills: []string{"url", "token"}}, {Title: "S", ShowsOnce: "signing"}}, "the last"},
		"two tests":         {[]integration.Step{{Title: "Paste", Fills: []string{"url", "token"}, Test: test}, {Title: "S", ShowsOnce: "signing"}, {Title: "Test", Test: test}}, "2 steps test"},
	} {
		s := base()
		s.Steps = c.steps
		got := stepProblems(s)
		if len(got) != 1 || !strings.Contains(got[0], c.want) {
			t.Errorf("%s: problems %q, want one about %q", name, got, c.want)
		}
	}
	// Other areas, and launchers with no steps yet, aren't checked here.
	s := base()
	s.Area = integration.AreaTaskSource
	s.Steps = nil
	if got := stepProblems(s); len(got) != 0 {
		t.Errorf("a task source without steps: %q", got)
	}
}

// The adapter's own Answer reads the body as it was sent (a token
// endpoint's fake reads its form), and may write more than once.
func TestAnswerSeesTheBody(t *testing.T) {
	t.Parallel()
	f := Start(t, integration.Spec{Name: "kit_body", Title: "Kit body"})
	f.Serve(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Write([]byte(`{"got":`))
		w.Write([]byte(strconv.Quote(string(b)) + `}`))
	})
	var out struct{ Got string }
	if _, err := f.Client.JSON(context.Background(), integration.Request{Method: http.MethodPost, URL: f.URL + "/x", Body: []byte("a=1")}, nil, &out); err != nil {
		t.Fatal(err)
	}
	if out.Got != "a=1" {
		t.Errorf("the answer read the body %q, want %q", out.Got, "a=1")
	}
}
