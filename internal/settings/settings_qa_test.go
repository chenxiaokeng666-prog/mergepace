package settings

import (
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

// The QA tester setting and its address go over the server's, empty keeps
// the server's, and turning it on is the only looser move.
func TestQASetting(t *testing.T) {
	t.Parallel()

	base := config.Default()
	on := Settings{QA: " After_Deploy ", QAURL: " https://qa.example.com/ "}.Clean()
	c := on.Apply(base)
	if c.QALevel() != config.QAAfterDeploy || c.QAAddress() != "https://qa.example.com/" {
		t.Fatalf("applied: %q %q", c.QALevel(), c.QAAddress())
	}
	if got := (Settings{}).Apply(base); got.QALevel() != config.QAOff || got.QAAddress() != "" {
		t.Fatalf("empty: %q %q", got.QALevel(), got.QAAddress())
	}
	if got := QALooser(base, c); len(got) != 1 || !strings.HasPrefix(got[0], "Looser: An agent may use your app") {
		t.Fatalf("on: %v", got)
	}
	daily := Settings{QA: config.QADaily}.Apply(base)
	if got := QALooser(c, daily); got != nil {
		t.Fatalf("changing when it runs: %v", got)
	}
	if got := QALooser(c, base); got != nil {
		t.Fatalf("off: %v", got)
	}
	weird := Settings{QA: "sometimes"}.Apply(base)
	if got := QALooser(weird, c); len(got) != 1 {
		t.Fatalf("an unreadable value counts as off: %v", got)
	}
}

func TestQAValidate(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		st   Settings
		want string
	}{
		{"unknown level", Settings{QA: "hourly"}, "The QA tester setting must be one of the choices shown."},
		{"plain http", Settings{QAURL: "http://qa.example.com/"}, "must be a full https:// address"},
	} {
		st := good("acme/app", time.Now())
		st.QA, st.QAURL = tc.st.QA, tc.st.QAURL
		err := st.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	ok := good("acme/app", time.Now())
	ok.QA, ok.QAURL = config.QADaily, "https://qa.example.com/"
	if err := ok.Validate(); err != nil {
		t.Errorf("good: %v", err)
	}
}
