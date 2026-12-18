package settings

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

func TestSourcesDefaultRoundTripAndUnreadable(t *testing.T) {
	t.Parallel()
	base := config.Default()
	var old Settings // a row saved before the field existed
	if err := json.Unmarshal([]byte(`{"repo":"acme/app","label":"ready"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.Sources != nil || !reflect.DeepEqual(old.Apply(base).Tasks.Sources, []string{"github"}) {
		t.Fatalf("old row: %+v", old.Apply(base).Tasks.Sources)
	}
	if got := From("acme/app", base).Apply(base).Tasks.Sources; !reflect.DeepEqual(got, []string{"github"}) {
		t.Fatalf("defaults: %v", got)
	}
	s := &Store{Base: base}
	st := good("acme/app", time.Unix(1000, 0))
	st.Sources = &Sources{Builtin: true}
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	if got := s.Config("acme/app").Tasks.Sources; !reflect.DeepEqual(got, []string{"builtin"}) {
		t.Fatalf("saved: %v", got)
	}
	b, _ := json.Marshal(st)
	var back Settings
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back.Sources, st.Sources) {
		t.Fatalf("round trip: %v %+v", err, back.Sources)
	}
	var bad Settings
	if err := json.Unmarshal([]byte(`{"repo":"a/b","sources":{"github":"yes","hook":true}}`), &bad); err != nil {
		t.Fatal(err)
	}
	if got := bad.Apply(base).Tasks.Sources; !reflect.DeepEqual(got, []string{"hook"}) {
		t.Fatalf("unreadable value must count as off: %v", got)
	}
}

func TestConflictsSetting(t *testing.T) {
	t.Parallel()

	base := config.Default()
	if !base.ConflictsOn() || !(Settings{}).Apply(base).ConflictsOn() {
		t.Fatal("conflict fixes should be on by default")
	}
	if c := (Settings{Conflicts: "off"}).Apply(base); c.ConflictsOn() {
		t.Error("off should turn them off")
	}
	if c := (Settings{Conflicts: "on"}).Apply(config.Config{Conflicts: "off"}); !c.ConflictsOn() {
		t.Error("on should turn them on")
	}
	if (config.Config{Conflicts: "maybe"}).ConflictsOn() {
		t.Error("a value Mergepace can't read counts as off")
	}
	if err := (Settings{Repo: "acme/app", Conflicts: "maybe"}).Validate(); err == nil {
		t.Error("an unreadable value should be refused")
	}
	if got := (Settings{Conflicts: " OFF "}).Clean().Conflicts; got != "off" {
		t.Errorf("clean: %q", got)
	}
}
