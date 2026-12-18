package azuredevops

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestCheckEvent(t *testing.T) {
	t.Parallel()
	secret := []byte("hook-secret-41c2")
	with := func(vals ...string) http.Header {
		h := http.Header{}
		for _, v := range vals {
			h.Add(TokenHeader, v)
		}
		return h
	}
	if err := noAdapter.CheckEvent(with("hook-secret-41c2"), nil, secret); err != nil {
		t.Fatalf("the right secret refused: %v", err)
	}
	// Header names are matched as net/http does, whatever their case.
	h := http.Header{}
	h.Set("x-mergepace-token", "hook-secret-41c2")
	if err := noAdapter.CheckEvent(h, nil, secret); err != nil {
		t.Fatalf("the right secret in lower case refused: %v", err)
	}
	for name, c := range map[string]struct {
		h      http.Header
		secret []byte
	}{
		"wrong":          {with("hook-secret-41c3"), secret},
		"longer":         {with("hook-secret-41c2x"), secret},
		"missing":        {http.Header{}, secret},
		"empty":          {with(""), secret},
		"repeated":       {with("hook-secret-41c2", "hook-secret-41c2"), secret},
		"right, wrong":   {with("hook-secret-41c2", "other"), secret},
		"never set":      {with(""), nil},
		"never set sent": {with("hook-secret-41c2"), nil},
	} {
		err := noAdapter.CheckEvent(c.h, nil, c.secret)
		if !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: %v; want ErrBadToken", name, err)
			continue
		}
		if strings.Contains(err.Error(), "hook-secret") {
			t.Errorf("%s: the error holds a secret: %q", name, err)
		}
	}
}
