// Package email is the email notifier: it sends one plain-text message
// through the SMTP server the host sets in MERGEPACE_SMTP_URL, over
// STARTTLS only. It is off until that is set. Nothing here is wired to a
// page yet: people will choose what they get on their Account page.
package email

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/notifier"
)

// Name is the notifier's registered name.
const Name = "email"

// The two values the host sets.
const (
	EnvURL  = "MERGEPACE_SMTP_URL"
	EnvFrom = "MERGEPACE_EMAIL_FROM"
)

// Limits.
const (
	// DefaultTimeout is the time limit on one send, connection to quit.
	DefaultTimeout = 30 * time.Second
	maxBody        = 64 << 10
	maxSubject     = 200
)

// Setup lines a person reads.
const (
	notSetUp = "Email isn't set up on this server. Set " + EnvURL + " to your mail server's address, e.g. smtp://user:password@mail.example.com:587, and restart Mergepace."
	badURL   = "Email is off: " + EnvURL + " isn't an address Mergepace can use. Give it as smtp://user:password@host:587 (the password is optional) and restart Mergepace."
	badFrom  = "Email is off: " + EnvFrom + " isn't one email address. Give it as name@example.com and restart Mergepace."
)

// Notifier is the email notifier. Make one with New; the zero value is
// off.
type Notifier struct {
	// Dial opens the connection to host:port; net.Dialer's DialContext
	// when nil. It is for tests.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// TLS is the STARTTLS client config; its ServerName is set to the
	// server's host. A nil one verifies certificates as usual. For tests.
	TLS *tls.Config
	// Timeout is the limit on one send; DefaultTimeout when 0.
	Timeout time.Duration
	// Health records how the server answers; may be nil.
	Health *integration.Health
	// Now is the clock; time.Now when nil.
	Now func() time.Time

	host, port string // the server
	user       string
	password   string // a secret: never logged, returned or put in an error
	from       string // the From address
	problem    string // why it is off ("" when on)
}

var _ notifier.Notifier = (*Notifier)(nil)

func init() { notifier.Registry.Register(&Notifier{problem: notSetUp}) }

// New reads the two values once, from getenv (os.Getenv in production),
// and returns the notifier. A missing or bad value turns it off: Setup
// says what to set. host is the server's own host name for the default
// From (mergepace@host); "" uses the machine's name.
func New(getenv func(string) string, host string) *Notifier {
	n := &Notifier{}
	raw := strings.TrimSpace(getenv(EnvURL))
	if raw == "" {
		n.problem = notSetUp
		return n
	}
	// url.Parse errors quote the address, password included: never wrap
	// them.
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "smtp" || u.Hostname() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		n.problem = badURL
		return n
	}
	n.host, n.port = u.Hostname(), u.Port()
	if n.port == "" {
		n.port = "587"
	}
	if p, err := net.LookupPort("tcp", n.port); err != nil || p == 0 {
		n.problem = badURL
		return n
	}
	if u.User != nil {
		n.user = u.User.Username()
		n.password, _ = u.User.Password()
	}
	from := strings.TrimSpace(getenv(EnvFrom))
	if from == "" {
		if host == "" {
			host, _ = os.Hostname()
		}
		if host == "" {
			host = "localhost"
		}
		from = "mergepace@" + host
	}
	a, err := address(from)
	if err != nil {
		n.problem = badFrom
		return n
	}
	n.from = a
	return n
}

// address checks s is one plain email address (no name, no line breaks)
// and returns it.
func address(s string) (string, error) {
	if s == "" || strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r) || r == '<' || r == '>' || r == ','
	}) >= 0 {
		return "", errors.New("not an address")
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" {
		return "", errors.New("not an address")
	}
	return s, nil
}

// IsAddress says s is one plain email address (no name, spaces or line
// breaks): what Send accepts as its to.
func IsAddress(s string) bool {
	_, err := address(s)
	return err == nil
}

// Name returns "email".
func (n *Notifier) Name() string { return Name }

// Spec describes the notifier. It has no options or secrets of its own:
// the host sets the server in the environment, and what each person gets
// is chosen on Account.
func (n *Notifier) Spec() integration.Spec {
	return integration.Spec{Name: Name, Title: "Email", Area: integration.AreaNotifier, Docs: "docs/email.md"}
}

// On reports whether the server's two values are set and usable.
func (n *Notifier) On() bool { return n.problem == "" }

// Setup says what to set, in one plain line; "" when it is on.
func (n *Notifier) Setup() string { return n.problem }

func (n *Notifier) target() string { return strings.ToLower(net.JoinHostPort(n.host, n.port)) }

func (n *Notifier) now() time.Time {
	if n.Now != nil {
		return n.Now()
	}
	return time.Now()
}

// Send sends m to the address to, once: one connection, one message.
// Errors are plain words and never hold the password, the server's
// address or what the server said.
func (n *Notifier) Send(ctx context.Context, to string, m notifier.Message) error {
	if !n.On() {
		return errors.New(n.problem)
	}
	rcpt, err := address(to)
	if err != nil {
		return errors.New("the email address isn't one plain address (no name, spaces or line breaks): fix it and try again")
	}
	msg, err := n.build(rcpt, m)
	if err != nil {
		return err
	}
	if st := n.Health.Get(Name, n.target()); st.State == integration.Unavailable && n.now().Before(st.RetryAt) {
		return fmt.Errorf("the mail server isn't answering (%s): Mergepace waits a little before trying again", st.Reason)
	}
	begin := n.now()
	reason, err := n.deliver(ctx, rcpt, msg)
	n.Health.Record(Name, n.target(), begin, n.now().Sub(begin), reason)
	return err
}
