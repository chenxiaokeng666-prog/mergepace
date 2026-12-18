package bitbucket

import (
	"errors"
	"net/http"

	"github.com/mergepace/mergepace/internal/integration/sign"
)

// SignatureHeader is where Bitbucket puts a webhook's signature:
// "sha256=" and the hex HMAC-SHA256 of the body under the webhook's
// secret.
const SignatureHeader = "X-Hub-Signature"

// ErrBadSignature is a webhook whose signature is missing or doesn't
// match its secret. It says nothing about the secret.
var ErrBadSignature = errors.New("the webhook from Bitbucket isn't signed with the secret Mergepace gave it, so Mergepace ignored it: add the webhook again with Mergepace's secret")

// CheckEvent checks an incoming webhook with headers h (codehost.Hooker):
// exactly one signature, made with secret over the exact body, compared in
// constant time (sign.Verify). An empty secret, a missing signature or
// more than one are refused.
func (*Adapter) CheckEvent(h http.Header, body, secret []byte) error {
	sigs := h.Values(SignatureHeader)
	if len(sigs) != 1 || !sign.Verify(secret, body, sigs[0]) {
		return ErrBadSignature
	}
	return nil
}
