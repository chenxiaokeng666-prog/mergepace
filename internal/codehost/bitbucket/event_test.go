package bitbucket

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/integration/sign"
)

func TestCheckEvent(t *testing.T) {
	t.Parallel()
	secret := []byte("hook-secret-9b2e")
	body := []byte(`{"repository":{"uuid":"{22222222-2222-2222-2222-222222222222}"}}`)
	good := sign.Sign(secret, body)
	for _, tc := range []struct {
		name   string
		secret []byte
		sigs   []string
		body   []byte
		ok     bool
	}{
		{name: "the right secret", secret: secret, sigs: []string{good}, body: body, ok: true},
		{name: "upper-case hex", secret: secret, sigs: []string{"sha256=" + strings.ToUpper(strings.TrimPrefix(good, "sha256="))}, body: body, ok: true},
		{name: "a wrong secret", secret: secret, sigs: []string{sign.Sign([]byte("other"), body)}, body: body},
		{name: "no signature", secret: secret, body: body},
		{name: "an empty signature", secret: secret, sigs: []string{""}, body: body},
		{name: "no prefix", secret: secret, sigs: []string{strings.TrimPrefix(good, "sha256=")}, body: body},
		{name: "another body", secret: secret, sigs: []string{good}, body: append([]byte(nil), append(body, ' ')...)},
		{name: "two signatures", secret: secret, sigs: []string{good, good}, body: body},
		{name: "no secret set", sigs: []string{sign.Sign(nil, body)}, body: body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := http.Header{}
			for _, s := range tc.sigs {
				h.Add(SignatureHeader, s)
			}
			err := (&Adapter{}).CheckEvent(h, tc.body, tc.secret)
			if (err == nil) != tc.ok {
				t.Fatalf("CheckEvent = %v, want ok %v", err, tc.ok)
			}
			if err != nil {
				if !errors.Is(err, ErrBadSignature) {
					t.Errorf("err = %v, want ErrBadSignature", err)
				}
				if strings.Contains(err.Error(), string(secret)) {
					t.Errorf("the secret shows in the error: %v", err)
				}
			}
		})
	}
}
