package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

// The Rules page shows the merge train and its size, saves a size at once,
// turning the train off at once, and turning it on again only after its
// "Looser:" line (#5872).
func TestRulesMergeTrain(t *testing.T) {
	t.Parallel()
	site, app := settingsSite(t)
	inForce := func() config.Config { return app.Settings.For("acme/app").Apply(app.Settings.Base) }
	c := noFollow()
	_, body := get(t, c, site.URL+"/r/acme/app/rules?open=more")
	for _, want := range []string{`<input type="radio" name="train" value="auto" checked form="rules-form">`, `<input type="radio" name="train" value="off" form="rules-form">`,
		`name="train_size" value="6"`, "Automatic, up to 6 pull requests"} {
		if !strings.Contains(body, want) {
			t.Errorf("no %s", want)
		}
	}
	v := openRules(t, c, site.URL)
	if v.Get("train") != config.TrainAuto || v.Get("train_size") != "6" {
		t.Fatalf("the page sends train %q size %q", v["train"], v["train_size"])
	}
	// A size: saved at once.
	v.Set("train_size", "4")
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("size: %d\n%s", resp.StatusCode, body)
	}
	if got := inForce(); got.TrainSize() != 4 || !got.TrainOn() {
		t.Fatalf("after the size: on %v size %d", got.TrainOn(), got.TrainSize())
	}
	// Off is stricter: saved at once.
	v = openRules(t, c, site.URL)
	v.Set("train", config.TrainOff)
	if resp, body := sendForm(t, c, site.URL, v); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("off: %d\n%s", resp.StatusCode, body)
	}
	if inForce().TrainOn() {
		t.Fatal("the train is still on")
	}
	// On again is looser: its line first, nothing saved until Use it.
	v = openRules(t, c, site.URL)
	v.Set("train", config.TrainAuto)
	resp, body := sendForm(t, c, site.URL, v)
	confirm, action, ok := confirmIn(body)
	if resp.StatusCode != http.StatusConflict || !ok || action != saveAllAction || !strings.HasPrefix(confirm, "Looser: Mergepace's merge train") {
		t.Fatalf("on: %d, %q\n%s", resp.StatusCode, confirm, body)
	}
	if inForce().TrainOn() {
		t.Fatal("saved before Use it")
	}
	w := pageForm(t, body)
	w.Set("repo", "acme/app")
	w.Set("action", action)
	if resp, body := sendForm(t, c, site.URL, w); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("Use it: %d\n%s", resp.StatusCode, body)
	}
	if !inForce().TrainOn() {
		t.Fatal("not on after Use it")
	}
}

// A train word or size Mergepace can't read is refused and saves nothing.
func TestRulesMergeTrainRefused(t *testing.T) {
	t.Parallel()
	site, app := settingsSite(t)
	c := noFollow()
	for field, value := range map[string]string{"train": "sometimes", "train_size": "99"} {
		v := openRules(t, c, site.URL)
		v.Set("label", "ready")
		v.Set(field, value)
		resp, body := sendForm(t, c, site.URL, v)
		if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Nothing was saved. In “How work is handed out”: ") {
			t.Errorf("%s=%q: %d", field, value, resp.StatusCode)
		}
		if _, ok := app.Settings.Get("acme/app"); ok {
			t.Fatalf("%s=%q: saved", field, value)
		}
	}
}
