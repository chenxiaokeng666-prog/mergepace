package settings

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
)

func TestPutOffAndShowAgain(t *testing.T) {
	var list []string
	list, err := PutOff(list, "task_label")
	if err != nil || !reflect.DeepEqual(list, []string{"task_label"}) {
		t.Fatalf("put off: %v %v", list, err)
	}
	if list, err = PutOff(list, "task_label"); err != nil || len(list) != 1 {
		t.Fatalf("duplicate: %v %v", list, err)
	}
	if list, err = PutOff(list, "required_check"); err != nil || len(list) != 2 {
		t.Fatalf("second: %v %v", list, err)
	}
	if list, err = ShowAgain(list, "task_label"); err != nil || !reflect.DeepEqual(list, []string{"required_check"}) {
		t.Fatalf("show again: %v %v", list, err)
	}
	if list, err = ShowAgain(list, "required_check"); err != nil || list != nil {
		t.Fatalf("last one: %#v %v, want nil", list, err)
	}
	if got, err := ShowAgain([]string{"a"}, "zz"); err != nil || len(got) != 1 {
		t.Fatalf("unknown key: %v %v", got, err)
	}
}

func TestShowAgainBadKeys(t *testing.T) {
	for _, k := range []string{"", "Task", "task-label", "task label", strings.Repeat("a", MaxPutOffKey+1)} {
		in := []string{"task_label"}
		got, err := ShowAgain(in, k)
		if err == nil || !strings.Contains(err.Error(), "lower-case") {
			t.Errorf("%q: got %v, want an error saying what is allowed", k, err)
		}
		if !reflect.DeepEqual(got, in) {
			t.Errorf("%q: list changed to %v", k, got)
		}
	}
}

func TestPutOffBadKeysAndCap(t *testing.T) {
	for _, k := range []string{"", "Task", "task-label", "task label", "label1", strings.Repeat("a", MaxPutOffKey+1)} {
		if _, err := PutOff(nil, k); err == nil || !strings.Contains(err.Error(), "lower-case") {
			t.Errorf("%q: got %v, want an error saying what is allowed", k, err)
		}
	}
	if _, err := PutOff(nil, strings.Repeat("a", MaxPutOffKey)); err != nil {
		t.Errorf("longest key refused: %v", err)
	}
	var list []string
	for i := 0; i < MaxPutOff; i++ {
		var err error
		if list, err = PutOff(list, strings.Repeat("k", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := PutOff(list, "one_more"); err == nil || len(got) != MaxPutOff {
		t.Fatalf("over the cap: %v %v", got, err)
	}
	if got, err := PutOff(list, "k"); err != nil || len(got) != MaxPutOff {
		t.Fatalf("a key already there at the cap: %v %v", got, err)
	}
}

func TestPutOffSavedValidatedAndReset(t *testing.T) {
	s := &Store{Base: config.Default()}
	now := time.Unix(1000, 0)
	st := good("acme/app", now)
	st.PutOff = []string{"task_label", "required_check"}
	if err := s.Set(st); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get("acme/app")
	if !reflect.DeepEqual(got.PutOff, []string{"task_label", "required_check"}) {
		t.Fatalf("saved: %v", got.PutOff)
	}
	// A save and restore round trip keeps the list.
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var back Settings
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back.PutOff, got.PutOff) {
		t.Fatalf("round trip: %v %v", back.PutOff, err)
	}
	for _, bad := range [][]string{{"Bad"}, {"a", "a"}} {
		st.PutOff = bad
		if err := s.Set(st); err == nil {
			t.Errorf("%v saved", bad)
		}
	}
	st.PutOff = nil
	for i := 0; i <= MaxPutOff; i++ {
		st.PutOff = append(st.PutOff, strings.Repeat("k", i+1))
	}
	if err := s.Set(st); err == nil {
		t.Error("a list over the cap saved")
	}
	s.Reset("acme/app", now)
	if _, ok := s.Get("acme/app"); ok {
		t.Fatal("reset kept the settings")
	}
}
