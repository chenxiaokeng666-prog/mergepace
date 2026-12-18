package web

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/integration/secret"
	"github.com/mergepace/mergepace/internal/settings"
)

// #467: the device-code sign-in, start to key, with its protections.
func TestDeviceCodeLogin(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	st, out := post(t, srv.URL+"/api/v1/cli/device", "", `{"machine":"build-box-1"}`)
	if st != http.StatusOK || out["interval"].(float64) != 5 || out["expires_in"].(float64) != 600 {
		t.Fatalf("start: %d %v", st, out)
	}
	user, device := out["user_code"].(string), out["device_code"].(string)
	if !regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`).MatchString(user) {
		t.Fatalf("user code %q", user)
	}
	poll := func() (int, map[string]any) {
		return post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`)
	}
	if _, out := poll(); out["error"] != "authorization_pending" {
		t.Fatalf("first poll: %v", out)
	}
	if _, out := poll(); out["error"] != "slow_down" || out["interval"].(float64) != 10 {
		t.Fatalf("polling too fast: %v", out)
	}

	// The page never takes the code from the address.
	if _, page := get(t, c, srv.URL+"/cli/device?user_code="+url.QueryEscape(user)); strings.Contains(page, user) || !strings.Contains(page, "Only enter a code you just got from your own terminal") {
		t.Fatal("code pre-filled, or no warning")
	}
	send := func(v url.Values) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", srv.URL)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := send(url.Values{"user_code": {"BBBB-BBBB"}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong code: %d", code)
	}
	// Step 1: where it came from (code typed in lower case, no dash).
	code, page := send(url.Values{"user_code": {strings.ToLower(strings.ReplaceAll(user, "-", ""))}})
	if code != http.StatusOK || !strings.Contains(page, "build-box-1") || !strings.Contains(page, "Asked at") || !strings.Contains(page, `name="approve"`) {
		t.Fatalf("details: %d", code)
	}
	// Step 2: approve.
	if code, page := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {"builder"}, "repo": {"acme/app"}}); code != http.StatusOK || !strings.Contains(page, "Approved") {
		t.Fatalf("approve: %d %s", code, page)
	}
	now = now.Add(11 * time.Second)
	st, out = poll()
	if st != http.StatusOK || out["role"] != "builder" || !strings.HasPrefix(out["token"].(string), agenttoken.Prefix) {
		t.Fatalf("key: %d %v", st, out)
	}
	now = now.Add(11 * time.Second)
	if _, out := poll(); out["error"] != "expired_token" {
		t.Fatalf("second key from one code: %v", out)
	}
	// Logged, and shown once on the person's next page.
	logged := false
	for _, e := range app.Events.Recent("acme/app", 10) {
		if e.Kind == events.WorkerKeyMade && strings.Contains(e.Detail, "by device code") && strings.Contains(e.Detail, "build-box-1") {
			logged = true
		}
	}
	if !logged {
		t.Fatal("not in the event log")
	}
	if _, page := get(t, c, srv.URL+"/"); !strings.Contains(page, "access key was made with a code for &#34;build-box-1&#34;") {
		t.Fatalf("no notice on the next page:\n%s", page)
	} else if !strings.Contains(page, ") at <time datetime=") {
		t.Fatalf("the notice's time isn't in the viewer's time zone (#1264):\n%s", page)
	}
	if _, page := get(t, c, srv.URL+"/"); strings.Contains(page, "access key was made with a code") {
		t.Fatal("notice shown twice")
	}
}

// #467: codes end after 10 minutes; asking and guessing are limited per
// address.
func TestDeviceCodeLimits(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	_, out := post(t, srv.URL+"/api/v1/cli/device", "", `{}`)
	device := out["device_code"].(string)
	now = now.Add(deviceFor)
	if _, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`); out["error"] != "expired_token" {
		t.Fatalf("after 10 minutes: %v", out)
	}
	for i := 1; i < deviceAsksPerAddr; i++ {
		if st, _ := post(t, srv.URL+"/api/v1/cli/device", "", `{}`); st != http.StatusOK {
			t.Fatalf("ask %d: %d", i, st)
		}
	}
	if st, _ := post(t, srv.URL+"/api/v1/cli/device", "", `{}`); st != http.StatusOK {
		// The first ask was 10 minutes ago and no longer counts.
		t.Fatalf("ask %d: %d", deviceAsksPerAddr, st)
	}
	if st, _ := post(t, srv.URL+"/api/v1/cli/device", "", `{}`); st != http.StatusTooManyRequests {
		t.Fatalf("over the limit: %d", st)
	}
	wrong := func() int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader("user_code=BBBBBBBB"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", srv.URL)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for i := 0; i < deviceTriesPerAddr; i++ {
		wrong()
	}
	if code := wrong(); code != http.StatusTooManyRequests {
		t.Fatalf("guessing past the limit: %d", code)
	}
}

// A new address refused because the server counts as many addresses as it
// may (deviceAddrsMax) is told the server is busy, not that it asked too
// often; an address over its own limit still is.
func TestDeviceAddrCapSaysBusy(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	// One ask from here, so the maps exist and this address is known.
	if st, _ := post(t, srv.URL+"/api/v1/cli/device", "", `{}`); st != http.StatusOK {
		t.Fatalf("first ask: %d", st)
	}
	d := &app.devices
	d.mu.Lock()
	var here string
	for a := range d.asks {
		here = a
	}
	others := map[string][]time.Time{}
	for i := range deviceAddrsMax {
		others[fmt.Sprintf("198.51.%d.%d", i/256, i%256)] = []time.Time{now}
	}
	d.asks, d.tries = others, others
	d.mu.Unlock()
	st, out := post(t, srv.URL+"/api/v1/cli/device", "", `{}`)
	if st != http.StatusServiceUnavailable || out["error"] != msgDeviceBusy {
		t.Fatalf("a new address past the cap: %d %v", st, out)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader("user_code=BBBBBBBB"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "The server is busy") {
		t.Fatalf("a code typed from a new address past the cap: %d %s", resp.StatusCode, body)
	}
	// A known address over its own limit is told so.
	d.mu.Lock()
	full := make([]time.Time, deviceAsksPerAddr)
	for i := range full {
		full[i] = now
	}
	d.asks = map[string][]time.Time{here: full}
	d.mu.Unlock()
	if st, out := post(t, srv.URL+"/api/v1/cli/device", "", `{}`); st != http.StatusTooManyRequests || !strings.Contains(fmt.Sprint(out["error"]), "from here") {
		t.Fatalf("over this address's limit: %d %v", st, out)
	}
}

// capStore refuses every count; DeviceCount answers n (or err).
type capStore struct {
	SignInStore
	n   int
	err error
}

func (c *capStore) AddDeviceCount(context.Context, string, string, int, int, time.Time, time.Time) (bool, error) {
	return false, nil
}

func (c *capStore) DeviceCount(context.Context, string, string, time.Time) (int, error) {
	return c.n, c.err
}

// With the counts in the database, a refusal for the cap on addresses
// says the server is busy; one for this address's own limit, or one that
// can't be told apart, says too many were asked for from here.
func TestDeviceAddrCapSaysBusySaved(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		db   *capStore
		code int
		want string
	}{
		{"cap on addresses", &capStore{n: 0}, http.StatusServiceUnavailable, msgDeviceBusy},
		{"this address's limit", &capStore{n: deviceAsksPerAddr}, http.StatusTooManyRequests, "from here"},
		{"count fails", &capStore{err: io.ErrUnexpectedEOF}, http.StatusTooManyRequests, "from here"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, app := connectorApp(t, "write")
			app.Tokens, _ = agenttoken.NewSigner(testKey)
			app.Launch.Sealer, _ = secret.NewSealer(testKey)
			app.SignIns = func() SignInStore { return tc.db }
			w := httptest.NewRecorder()
			app.apiDeviceStart(w, httptest.NewRequest(http.MethodPost, "/api/v1/cli/device", strings.NewReader(`{}`)))
			if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
		})
	}
}

// A key approved but never collected is cancelled when its code ends; a
// cross-site form is refused; idle addresses are forgotten (#483 review).
func TestDeviceCodeUncollectedKeyAndHygiene(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	_, out := post(t, srv.URL+"/api/v1/cli/device", "", `{"machine":"m"}`)
	user := out["user_code"].(string)
	form := func(origin string, v url.Values) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", origin)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	approve := url.Values{"user_code": {user}, "approve": {"1"}, "role": {"builder"}, "repo": {"acme/app"}}
	if code := form("https://evil.example", approve); code != http.StatusForbidden {
		t.Fatalf("cross-site approve: %d", code)
	}
	if code := form(srv.URL, approve); code != http.StatusOK {
		t.Fatalf("approve: %d", code)
	}
	if liveWorkerKeys(app) != 1 {
		t.Fatal("no key made")
	}
	// The CLI never comes back; the code ends; the next request prunes.
	now = now.Add(deviceFor + time.Minute)
	post(t, srv.URL+"/api/v1/cli/device", "", `{}`)
	if liveWorkerKeys(app) != 0 {
		t.Fatal("an approved key nobody collected still works")
	}
	app.devices.mu.Lock()
	addrs := len(app.devices.asks)
	app.devices.mu.Unlock()
	if addrs != 1 {
		t.Fatalf("%d addresses kept, want only the one that just asked", addrs)
	}
}

// #796: notes about keys made by device code are kept by account ID, so a
// renamed login still gets them and whoever takes the old login doesn't.
// Without sign-in IDs, by login (any case).
func TestDeviceNoticeKeyFollowsTheAccount(t *testing.T) {
	t.Parallel()

	if noticeKey("octo", 1) != noticeKey("octocat", 1) {
		t.Fatal("a renamed login loses its notes")
	}
	if noticeKey("octo", 1) == noticeKey("octo", 2) {
		t.Fatal("the old login's new owner gets the notes")
	}
	if noticeKey("Octo", 0) != noticeKey("octo", 0) || noticeKey("octo", 0) == noticeKey("octo", 1) {
		t.Fatal("login keys: wrong")
	}
}

// The CLI's line names the role (#1182): the code's page picks it, and
// the answer lists the keys in "keys" as the browser sign-in does. A CLI
// that keeps one key per role (both) gets one key per role from one
// approval, in one setup group.
func TestDeviceCodeRole(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	send := func(v url.Values) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", srv.URL)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	start := func(body string) (user, device string) {
		t.Helper()
		st, out := post(t, srv.URL+"/api/v1/cli/device", "", body)
		if st != http.StatusOK {
			t.Fatalf("start: %d %v", st, out)
		}
		return out["user_code"].(string), out["device_code"].(string)
	}
	collect := func(device string) map[string]any {
		t.Helper()
		now = now.Add(11 * time.Second)
		st, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`)
		if st != http.StatusOK {
			t.Fatalf("key: %d %v", st, out)
		}
		return out
	}

	// role=reviewer: preselected on the page.
	user, device := start(`{"machine":"box","role":"reviewer","both":true}`)
	if _, page := send(url.Values{"user_code": {user}}); !strings.Contains(page, `value="reviewer" checked`) || strings.Contains(page, `value="builder" required checked`) {
		t.Fatalf("reviewer not picked:\n%s", page)
	}
	if code, page := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {"reviewer"}, "repo": {"acme/app"}}); code != http.StatusOK || !strings.Contains(page, "Approved") {
		t.Fatalf("approve: %d %s", code, page)
	}
	out := collect(device)
	keys, _ := out["keys"].([]any)
	if out["role"] != "reviewer" || len(keys) != 1 || keys[0].(map[string]any)["token"] != out["token"] {
		t.Fatalf("one key: %v", out)
	}

	// Builder and reviewer, from a CLI that keeps both: two keys, one group.
	user, device = start(`{"machine":"box","role":"both","both":true}`)
	if code, page := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {"both"}, "repo": {"acme/app"}}); code != http.StatusOK || !strings.Contains(page, "Approved") {
		t.Fatalf("approve both: %d %s", code, page)
	}
	out = collect(device)
	keys, _ = out["keys"].([]any)
	if len(keys) != 2 {
		t.Fatalf("both: %v", out)
	}
	var roles, groups []string
	for _, k := range keys {
		cl, err := app.Tokens.Check(k.(map[string]any)["token"].(string), now)
		if err != nil {
			t.Fatal(err)
		}
		roles, groups = append(roles, cl.Role), append(groups, cl.Group)
	}
	if strings.Join(roles, ",") != "builder,reviewer" || groups[0] == "" || groups[0] != groups[1] {
		t.Fatalf("roles %v, groups %v", roles, groups)
	}

	// A CLI that keeps one key can't get two: "both" picks nothing.
	user, _ = start(`{"machine":"box","role":"both"}`)
	if code, _ := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {"both"}, "repo": {"acme/app"}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("both from a one-key CLI: %d", code)
	}

	// The planner role (launch design, "Launchers serve several roles"):
	// refused while the planner setting is off (#2477), accepted once it's
	// on, though this page doesn't offer it. Its worker key has no work to
	// wait for: no question waits.
	user, _ = start(`{"machine":"box"}`)
	if code, page := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {"planner"}, "repo": {"acme/app"}}); code != http.StatusUnprocessableEntity || !strings.Contains(page, "The planner is off in acme/app") {
		t.Fatalf("approve planner while it's off: %d %s", code, page)
	}
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) { st.Planner = config.PlannerQuestions }); err != nil {
		t.Fatal(err)
	}
	user, device = start(`{"machine":"box"}`)
	if code, page := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {"planner"}, "repo": {"acme/app"}}); code != http.StatusOK || !strings.Contains(page, "Approved") {
		t.Fatalf("approve planner: %d %s", code, page)
	}
	out = collect(device)
	if out["role"] != "planner" {
		t.Fatalf("planner: %v", out)
	}
	if code, peek := post(t, srv.URL+"/api/v1/work/peek", out["token"].(string), `{"repo":"acme/app"}`); code != http.StatusOK || peek["role"] != "planner" || peek["work"] != false || peek["prs"] != nil || peek["pr_tasks"] != nil {
		t.Fatalf("a planner key's work: %d %v", code, peek)
	}
	// The improver role (launch design, "More roles, started by
	// Mergepace"): accepted too, and its key has no work to wait for yet.
	user, device = start(`{"machine":"box"}`)
	if code, page := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {"improver"}, "repo": {"acme/app"}}); code != http.StatusOK || !strings.Contains(page, "Approved") {
		t.Fatalf("approve improver: %d %s", code, page)
	}
	out = collect(device)
	if out["role"] != "improver" {
		t.Fatalf("improver: %v", out)
	}
	if code, peek := post(t, srv.URL+"/api/v1/work/peek", out["token"].(string), `{"repo":"acme/app"}`); code != http.StatusOK || peek["role"] != "improver" || peek["work"] != false || peek["prs"] != nil || peek["pr_tasks"] != nil {
		t.Fatalf("an improver key's work: %d %v", code, peek)
	}
	// Unknown roles are still refused.
	for _, role := range []string{"planners", "Planner", "Triage", "triager"} {
		user, _ = start(`{"machine":"box"}`)
		if code, _ := send(url.Values{"user_code": {user}, "approve": {"1"}, "role": {role}, "repo": {"acme/app"}}); code != http.StatusUnprocessableEntity {
			t.Errorf("role %q: %d, want refused", role, code)
		}
	}
}

// #1860: a key cancelled after the device code is approved and before the
// CLI collects it isn't handed out, and the rest of that sign-in is
// cancelled too.
func TestDeviceCodeCancelledMeanwhile(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	_, out := post(t, srv.URL+"/api/v1/cli/device", "", `{"machine":"box","role":"both","both":true}`)
	user, device := out["user_code"].(string), out["device_code"].(string)
	v := url.Values{"user_code": {user}, "approve": {"1"}, "role": {"both"}, "repo": {"acme/app"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	live := app.Issued.Live(now)
	if resp.StatusCode != http.StatusOK || len(live) != 2 {
		t.Fatalf("approve: %d, %d keys", resp.StatusCode, len(live))
	}
	if _, err := app.Issued.Cancel(live[0].Nonce, "octo", now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Second)
	st, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`)
	if st != http.StatusBadRequest || out["error"] != "access_denied" || out["token"] != nil {
		t.Fatalf("a cancelled key handed out: %d %v", st, out)
	}
	if msg, _ := out["error_description"].(string); msg != "This sign-in's keys were cancelled after it was approved. Sign in again: run mergepace login --code." {
		t.Fatalf("message %q", msg)
	}
	if n := liveWorkerKeys(app); n != 0 {
		t.Fatalf("%d keys of the sign-in still work", n)
	}
}

// #1871: when the key list can't vouch for the keys right now (ErrNotRead),
// the device sign-in is still cancelled (fail closed), but the answer says
// to try again in a moment, not that the code ran out; and handing the
// keys out never records them as used.
func TestDeviceCodeKeysNotChecked(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	_, out := post(t, srv.URL+"/api/v1/cli/device", "", `{"machine":"box","role":"both","both":true}`)
	user, device := out["user_code"].(string), out["device_code"].(string)
	v := url.Values{"user_code": {user}, "approve": {"1"}, "role": {"both"}, "repo": {"acme/app"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(app.Issued.Live(now)) != 2 {
		t.Fatalf("approve: %d", resp.StatusCode)
	}
	// The code host can't say which repository is at the name right now.
	app.Issued.CurrentID = func(context.Context, string) (string, string) { return "", "" }
	now = now.Add(11 * time.Second)
	st, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`)
	if st != http.StatusServiceUnavailable || out["error"] != deviceKeysNotChecked || out["token"] != nil {
		t.Fatalf("keys not checked: %d %v", st, out)
	}
	if msg, _ := out["error_description"].(string); msg != "Couldn't check the keys. Run mergepace login --code again in a moment." {
		t.Fatalf("message %q", msg)
	}
	if n := liveWorkerKeys(app); n != 0 {
		t.Fatalf("%d keys of the sign-in still work", n)
	}
}

// #1888: ErrNotRead from the key list itself (still being read after a
// start, not from a repository's ID): the sign-in is cancelled all the
// same and the answer says to try again in a moment.
func TestDeviceCodeKeyListNotRead(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	_, out := post(t, srv.URL+"/api/v1/cli/device", "", `{"machine":"box"}`)
	user, device := out["user_code"].(string), out["device_code"].(string)
	v := url.Values{"user_code": {user}, "approve": {"1"}, "role": {"builder"}, "repo": {"acme/app"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || liveWorkerKeys(app) != 1 {
		t.Fatalf("approve: %d", resp.StatusCode)
	}
	// The saved keys have to be read again before any is trusted.
	app.Issued.WaitForSaved()
	now = now.Add(11 * time.Second)
	st, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`)
	if st != http.StatusServiceUnavailable || out["error"] != deviceKeysNotChecked || out["token"] != nil {
		t.Fatalf("key list not read: %d %v", st, out)
	}
	if msg, _ := out["error_description"].(string); msg != "Couldn't check the keys. Run mergepace login --code again in a moment." {
		t.Fatalf("message %q", msg)
	}
	// The sign-in's cancel is queued while the key list isn't read, and
	// applied once it is: no key is left live, held by nobody (#1917).
	app.Issued.Restore(nil)
	if n := liveWorkerKeys(app); n != 0 {
		t.Fatalf("%d keys left live once the list is read, want 0", n)
	}
	// The code is used up: asking again doesn't hand the keys out later.
	if st, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`); st == http.StatusOK || out["token"] != nil {
		t.Fatalf("asked again: %d %v", st, out)
	}
}

// #1898: a repository replaced by another of the same name between the
// approval and the collection: access_denied with the words for it, and
// every key of the sign-in is cancelled.
func TestDeviceCodeRepoReplacedMeanwhile(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	h := &repoIDHost{}
	h.set("acme/app", "42")
	withRepoIDs(app, h)
	now := time.Now()
	app.Now = func() time.Time { return now }
	_, out := post(t, srv.URL+"/api/v1/cli/device", "", `{"machine":"box","role":"both","both":true}`)
	user, device := out["user_code"].(string), out["device_code"].(string)
	v := url.Values{"user_code": {user}, "approve": {"1"}, "role": {"both"}, "repo": {"acme/app"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || liveWorkerKeys(app) != 2 {
		t.Fatalf("approve: %d, %d keys", resp.StatusCode, liveWorkerKeys(app))
	}
	h.set("acme/app", "43")
	now = now.Add(11 * time.Second)
	st, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`)
	if st != http.StatusBadRequest || out["error"] != "access_denied" || out["token"] != nil || out["keys"] != nil {
		t.Fatalf("a replaced repository's keys handed out: %d %v", st, out)
	}
	if msg, _ := out["error_description"].(string); msg != deviceRefused(agenttoken.ErrReplaced) {
		t.Fatalf("message %q", msg)
	}
	if n := liveWorkerKeys(app); n != 0 {
		t.Fatalf("%d keys of the sign-in still work", n)
	}
}

// #1888: each refusal of an approved code's keys says what happened.
func TestDeviceRefusedWords(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, c := range []struct {
		err  error
		want string
	}{
		{agenttoken.ErrNotListed, "has no record of this sign-in's keys"},
		{agenttoken.ErrCancelled, "were cancelled after it was approved"},
		{agenttoken.ErrReplaced, "was replaced by another with the same name"},
		{agenttoken.ErrExpired, "ran out before they were collected"},
		{agenttoken.ErrSignature, "no longer work on this server"},
	} {
		msg := deviceRefused(c.err)
		if !strings.Contains(msg, c.want) || !strings.HasSuffix(msg, " Sign in again: run mergepace login --code.") || seen[msg] {
			t.Errorf("%v: %q", c.err, msg)
		}
		seen[msg] = true
	}
}

// #1871: collecting an approved device code's keys doesn't change their
// "last used".
func TestDeviceCodeHandOutKeepsLastUsed(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	now := time.Now()
	app.Now = func() time.Time { return now }
	_, out := post(t, srv.URL+"/api/v1/cli/device", "", `{"machine":"box"}`)
	user, device := out["user_code"].(string), out["device_code"].(string)
	v := url.Values{"user_code": {user}, "approve": {"1"}, "role": {"builder"}, "repo": {"acme/app"}}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/cli/device", strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	now = now.Add(11 * time.Second)
	if st, out := post(t, srv.URL+"/api/v1/cli/device/token", "", `{"device_code":"`+device+`"}`); st != http.StatusOK || out["token"] == nil {
		t.Fatalf("collect: %d %v", st, out)
	}
	live := app.Issued.Live(now)
	if len(live) != 1 || !live[0].LastUsed.IsZero() {
		t.Fatalf("keys after the hand-out: %+v, want one never used", live)
	}
}
