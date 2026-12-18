package web

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/orglimits"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/usage"
)

// #1602: the safety stop gets through. With the key's organization over
// its calls cap, POST /api/v1/pause still pauses (and isn't counted
// against the organization), while other calls are still refused.
func TestAPIPauseGetsThroughOrgCallsCap(t *testing.T) {
	t.Parallel()

	app, u, _ := launcherServer(t)
	api := strings.TrimSuffix(u, "/launchers")
	l := orglimits.From(config.OrgLimits{CallsPerMinute: new(1)})
	app.limits().caps = &l
	key := agentToken(t, app, "acme/app")
	status := func() (int, string) {
		t.Helper()
		return call(t, "GET", api+"/status?repo=acme/app", key, "")
	}
	if code, body := status(); code == http.StatusTooManyRequests {
		t.Fatalf("under the cap: %s", body)
	}
	if code, body := status(); code != http.StatusTooManyRequests || !strings.Contains(body, msgTooManyOrgCalls("acme")) {
		t.Fatalf("over the cap: %d %s", code, body)
	}
	for i := range 2 {
		if code, body := call(t, "POST", api+"/pause", key, `{"repo":"acme/app"}`); code != http.StatusOK || !strings.Contains(body, `"paused": true`) {
			t.Fatalf("pause %d over the organization's cap: %d %s", i+1, code, body)
		}
	}
	if !app.StartsPaused("acme/app") {
		t.Fatal("not paused")
	}
	if code, body := status(); code != http.StatusTooManyRequests || !strings.Contains(body, msgTooManyOrgCalls("acme")) {
		t.Fatalf("another call after pausing: %d %s", code, body)
	}
}

func (quietUsage) Limits(_ context.Context, _ string, now time.Time) (route.UsageLimits, error) {
	return route.UsageLimits{On: true, QuietUntil: now.Add(time.Hour)}, nil
}

func (quietUsage) Reserve(context.Context, any, string, route.UsageLimits, route.Reservation) (usage.Hold, bool, error) {
	return usage.Hold{}, false, errors.New("nothing is reserved in quiet hours")
}

// A wait for the usage limits answers next_task and claim_task with its
// code, and is recorded as a task_asked naming the call (#314).
func TestAPIUsageWaitRecordedAsAsked(t *testing.T) {
	t.Parallel()

	srv, app, done := countingAPIServer(t, "secret", nil)
	defer done()
	app.Router.Usage = quietUsage{}
	code, out := post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"builder-1"}`)
	if code != 200 || out["status"] != "wait" || out["why"] != route.QuietHours || out["lease"] != nil {
		t.Fatalf("next in quiet hours: %d %v", code, out)
	}
	code, out = post(t, srv.URL+"/api/v1/claim", "secret", `{"repo":"acme/app","agent":"builder-2","task":"#6","paths":["web/index.html"]}`)
	if code != 200 || out["status"] != "wait" || out["why"] != route.QuietHours || out["lease"] != nil {
		t.Fatalf("claim in quiet hours: %d %v", code, out)
	}
	var details []string
	for _, e := range askedEvents(app) {
		details = append(details, e.Agent+": "+e.Detail)
	}
	if want := []string{"builder-1: quiet_hours via next_task", "builder-2: quiet_hours via claim_task"}; !reflect.DeepEqual(details, want) {
		t.Errorf("task_asked %v, want %v", details, want)
	}
	// claim_task's other answers aren't recorded.
	app.Router.Usage = nil
	if code, out := post(t, srv.URL+"/api/v1/claim", "secret", `{"repo":"acme/app","agent":"builder-3","task":"#6","paths":["web/index.html"]}`); code != 200 || out["status"] != "assigned" {
		t.Fatalf("claim without limits: %d %v", code, out)
	}
	if n := len(askedEvents(app)); n != 2 {
		t.Errorf("%d task_asked after a claim granted, want still 2", n)
	}
}

// A usage report with a start or end time more than 5 minutes ahead is
// refused with the field named, and nothing is saved (#3597).
func TestAPIUsageRefusesFutureTimes(t *testing.T) {
	t.Parallel()

	app, u, _ := launcherServer(t)
	srv := strings.TrimSuffix(u, "/api/v1/launchers")
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	fu := &fakeUsage{ids: map[string]bool{}}
	app.Usage = fu
	send := func(id, times string) (int, map[string]any) {
		return post(t, srv+"/api/v1/usage", sharedToken, `{"repo":"acme/app","report_id":"`+id+`","tokens":{"read":10}`+times+`}`)
	}
	for _, c := range []struct{ id, times, field string }{
		{"f1", `,"started_at":"2030-01-01T00:00:00Z"`, "started_at"},
		{"f2", `,"ended_at":"2030-01-01T00:00:00Z"`, "ended_at"},
		{"f3", `,"ended_at":"2026-11-22T12:05:01Z"`, "ended_at"},
	} {
		st, out := send(c.id, c.times)
		msg, _ := out["error"].(string)
		if st != http.StatusUnprocessableEntity || !strings.Contains(msg, `"`+c.field+`" is in the future`) || !strings.Contains(msg, "2026-11-22T12:00:00Z") {
			t.Errorf("%s: %d %v", c.id, st, out)
		}
	}
	if len(fu.got) != 0 {
		t.Errorf("%d reports saved after refusals, want none", len(fu.got))
	}
	// Within the 5 minutes of slack, and in the past, are accepted.
	if st, out := send("ok", `,"started_at":"2026-11-22T11:00:00Z","ended_at":"2026-11-22T12:04:59Z"`); st != http.StatusAccepted {
		t.Errorf("times within slack: %d %v", st, out)
	}
}
