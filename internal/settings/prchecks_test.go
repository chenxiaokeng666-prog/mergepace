package settings

import (
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/prchecks"
)

// The pull request checklist puts over the server's field by field: nil
// keeps the server's, a saved list Mergepace can't read counts as the
// default (never as matching nothing), and a new one is refused.
func TestPRChecklistSetting(t *testing.T) {
	t.Parallel()
	off := false
	base := config.Default()
	base.PRChecklist = prchecks.Settings{Docs: &off, CodeFiles: []string{"src/**"}}
	st := good("acme/app", time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC))
	if o := st.Apply(base).PRChecklistInForce(); o.Docs || !reflect.DeepEqual(o.CodeFiles, []string{"src/**"}) {
		t.Fatalf("unset: %+v, want the server's", o)
	}
	st.PRChecklist = &prchecks.Settings{Tests: &off, TestFiles: []string{"spec/**"}}
	if err := st.Validate(); err != nil {
		t.Fatal(err)
	}
	o := st.Apply(base).PRChecklistInForce()
	if o.Tests || o.Docs || !reflect.DeepEqual(o.CodeFiles, []string{"src/**"}) || !reflect.DeepEqual(o.TestFiles, []string{"spec/**"}) {
		t.Fatalf("saved: %+v", o)
	}
	st.PRChecklist = &prchecks.Settings{TestFiles: []string{""}}
	if err := st.Validate(); err == nil {
		t.Fatal("Validate took an empty pattern")
	}
	if o := st.Apply(base).PRChecklistInForce(); !reflect.DeepEqual(o.TestFiles, prchecks.DefaultTests) {
		t.Fatalf("unreadable: %v, want the default", o.TestFiles)
	}
}
