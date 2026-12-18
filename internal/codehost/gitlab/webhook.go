package gitlab

import (
	"errors"
	"net/http"

	"github.com/mergepace/mergepace/internal/integration/sign"
)

// TokenHeader is the header GitLab puts each project webhook's secret
// token in.
const TokenHeader = "X-Gitlab-Token"

// ErrBadToken is a webhook whose secret token is missing or wrong. It
// says nothing of either token.
var ErrBadToken = errors.New("the webhook's secret token is missing or wrong: check that the webhook on GitLab is the one Mergepace added")

// CheckWebhook checks the secret token of a webhook GitLab sent: h must
// carry exactly one TokenHeader equal to secret, the token Mergepace set
// on that repository's webhook. The compare is constant time
// (sign.TokenEqual); a missing, repeated or wrong token, or a secret that
// was never set, is ErrBadToken.
func CheckWebhook(h http.Header, secret []byte) error {
	got := h.Values(TokenHeader)
	if len(got) != 1 || !sign.TokenEqual(secret, []byte(got[0])) {
		return ErrBadToken
	}
	return nil
}

// CheckEvent is CheckWebhook behind codehost.Hooker: GitLab doesn't sign
// the body, it sends the hook's token back, so body is unused.
func (*Adapter) CheckEvent(h http.Header, _, secret []byte) error {
	return CheckWebhook(h, secret)
}
