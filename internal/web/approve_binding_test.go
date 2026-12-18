package web

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// #6027: a refused approval key says why, and what to do next, instead
// of "isn't valid any more" for every reason: a key changed or cut short
// on the way (the run must send it again exactly), a cancelled one (stop).
// Each still refuses (fail closed), the run's own key is still taken, and
// neither the refusal nor the log line holds the key.
func TestApprovalKeyRefusalNamesReason(t *testing.T) {
	t.Parallel()

	_, app, _ := reviewerKeySite(t, "octo", 1)
	var logs bytes.Buffer
	app.Log = slog.New(slog.NewTextHandler(&logs, nil))
	octo := connectorCtx("octo", 1)
	const agent = "octo/rev-s-00000000a1"
	key := startInfoAs(t, app, "s-00000000a1").ApprovalKey
	if key == "" {
		t.Fatal("no approval key")
	}
	payload, sig, _ := strings.Cut(strings.TrimPrefix(key, agenttoken.Prefix), ".")
	flip := func(s string, i int) string {
		b := []byte(s)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		return string(b)
	}
	refusedWith := func(name, k, want string) {
		t.Helper()
		_, _, err := app.mcpApprovalKey(octo, "acme/app", agent, k)
		switch {
		case err == nil:
			t.Errorf("%s: taken", name)
		case !strings.Contains(err.Error(), want):
			t.Errorf("%s: %q, want it to say %q", name, err, want)
		case strings.Contains(err.Error(), key) || strings.Contains(err.Error(), sig):
			t.Errorf("%s: the refusal holds the key", name)
		}
	}
	const changed = "changed or cut short on the way. Send it again exactly"
	refusedWith("one character changed", agenttoken.Prefix+flip(payload, len(payload)/2)+"."+sig, changed)
	refusedWith("signature changed", agenttoken.Prefix+payload+"."+flip(sig, 3), changed)
	refusedWith("cut short", key[:len(key)-6], changed)
	refusedWith("cut in half", key[:len(key)/2], changed)

	// The key as given is still taken, with spaces around it too.
	if _, _, err := app.mcpApprovalKey(octo, "acme/app", agent, " "+key+"\n"); err != nil {
		t.Fatalf("the run's own key: %v", err)
	}

	c := mustClaims(t, app, key)
	if _, err := app.Issued.Cancel(c.Nonce, "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	refusedWith("cancelled", key, "was cancelled")

	if strings.Contains(logs.String(), sig) || strings.Contains(logs.String(), payload) {
		t.Error("the log holds the key")
	}
	if !strings.Contains(logs.String(), "approval key refused") {
		t.Errorf("no log line for the refusals: %s", logs.String())
	}
}

// #6027: every reason a key check gives maps to its own words; a key the
// list doesn't hold isn't called cancelled, though ErrNotListed matches
// ErrCancelled; one that may pass on its own says to try again; an
// unknown error still refuses.
func TestApprovalKeyRefusalWords(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		err       error
		want, not string
	}{
		{agenttoken.ErrMalformed, "changed or cut short", ""},
		{agenttoken.ErrSignature, "changed or cut short", ""},
		{agenttoken.ErrExpired, "reviewer run gets 3 hours", ""},
		{agenttoken.ErrNotListed, "no record of this approval key", "cancelled"},
		{agenttoken.ErrCancelled, "was cancelled", ""},
		{agenttoken.ErrNotRead, "Try again in a minute", ""},
		{agenttoken.ErrUnavailable, "Try again in a minute", ""},
		{agenttoken.ErrReplaced, "for another repository", ""},
		{agenttoken.ErrOtherRepo, "for another repository", ""},
		{errors.New("something new"), "say so on the pull request", ""},
	} {
		got := approvalKeyRefusal(tc.err)
		if got == nil {
			t.Errorf("%v: no refusal", tc.err)
			continue
		}
		if !strings.Contains(got.msg, tc.want) || (tc.not != "" && strings.Contains(got.msg, tc.not)) {
			t.Errorf("%v: %q, want %q", tc.err, got.msg, tc.want)
		}
	}
}
