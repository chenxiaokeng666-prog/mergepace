package azuredevops

import (
	"errors"
	"net/http"

	"github.com/mergepace/mergepace/internal/integration/sign"
)

// TokenHeader is the header Mergepace sets on each service hook it adds
// (the web hook's "HTTP headers"), holding a secret only Mergepace and
// that hook know. Azure DevOps signs nothing, so the secret is the check.
const TokenHeader = "X-Mergepace-Token"

// ErrBadToken is a service hook call whose secret is missing or wrong. It
// says nothing of either secret.
var ErrBadToken = errors.New("the service hook's secret is missing or wrong: check that the service hook on Azure DevOps is the one Mergepace added")

// CheckEvent is codehost.Hooker's CheckEvent: it checks the secret of a
// service hook call Azure DevOps sent. h must carry exactly one
// TokenHeader equal to secret, the one Mergepace set on that hook; Azure
// DevOps signs nothing, so body isn't part of the check. The compare is
// constant time (sign.TokenEqual); a missing, repeated or wrong secret, or
// a secret that was never set, is ErrBadToken.
func (*Adapter) CheckEvent(h http.Header, _, secret []byte) error {
	got := h.Values(TokenHeader)
	if len(got) != 1 || !sign.TokenEqual(secret, []byte(got[0])) {
		return ErrBadToken
	}
	return nil
}
