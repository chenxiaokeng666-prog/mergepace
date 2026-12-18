package identity

import (
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/integration"
)

type fake struct{ name string }

func (f fake) Name() string { return f.name }
func (f fake) Spec() integration.Spec {
	return integration.Spec{Name: f.name, Title: "Fake", Area: integration.AreaIdentity, Docs: "docs/fake.md"}
}

func TestRegistry(t *testing.T) {
	t.Parallel()
	var r Registry
	r.Register(fake{"b"})
	r.Register(fake{"a"})
	if got := r.Names(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("names %v", got)
	}
	if k, ok := r.Lookup("a"); !ok || k.Spec().Area != integration.AreaIdentity {
		t.Errorf("lookup a: %v %v", k, ok)
	}
	if _, ok := r.Lookup("c"); ok {
		t.Error("lookup of a kind never registered found one")
	}
	for name, f := range map[string]func(){
		"repeated name": func() { r.Register(fake{"a"}) },
		"bad name":      func() { r.Register(fake{"Not OK"}) },
		"nil":           func() { r.Register(nil) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			f()
		}()
	}
}
