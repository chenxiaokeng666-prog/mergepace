package email

import (
	"context"
	"crypto/tls"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/integration/integrationtest"
	"github.com/mergepace/mergepace/internal/notifier"
	"github.com/mergepace/mergepace/internal/notifier/email/emailtest"
)

// fakeSMTP is the shared fake mail server (emailtest): no real mail is
// sent.
type fakeSMTP = emailtest.Server

func newFake(t *testing.T) *fakeSMTP { return emailtest.New(t) }

// notifierFor points a Notifier at the fake over a loopback listener.
func notifierFor(t *testing.T, s *fakeSMTP, url string) (*Notifier, string) {
	t.Helper()
	port := s.Start(t)
	n := New(func(k string) string {
		if k == EnvURL {
			return strings.ReplaceAll(url, "PORT", port)
		}
		return ""
	}, "mergepace.example.com")
	if !n.On() {
		t.Fatalf("not on: %s", n.Setup())
	}
	return n, port
}

// trust makes n trust the certificate the fake presents.
func trust(n *Notifier, s *fakeSMTP) {
	n.TLS = &tls.Config{RootCAs: s.RootCAs()}
	n.Timeout = 5 * time.Second
}

var msg = notifier.Message{Subject: "2 things need you", Body: "Two pull requests wait.\nOpen Mergepace to see them."}

func TestSendOverStartTLS(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	n, _ := notifierFor(t, s, "smtp://user:pw-fake@127.0.0.1:PORT")
	trust(n, s)
	if err := n.Send(context.Background(), "person@example.com", msg); err != nil {
		t.Fatal(err)
	}
	msgs, conns, clear := s.Seen()
	_, _, _ = msgs, conns, clear
	if len(msgs) != 1 {
		t.Fatalf("%d messages, want exactly one per call", len(msgs))
	}
	m := msgs[0]
	for _, want := range []string{"From: mergepace@mergepace.example.com\r\n", "To: person@example.com\r\n", "Subject: 2 things need you\r\n", "text/plain", "Open Mergepace to see them.\r\n"} {
		if !strings.Contains(m, want) {
			t.Errorf("message lacks %q:\n%s", want, m)
		}
	}
	if strings.Contains(clear, "pw-fake") || strings.Contains(clear, "AUTH") {
		t.Errorf("the password or a sign-in went over the clear connection: %q", clear)
	}
}

func TestFromFromTheHost(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	_ = s
	n := New(func(k string) string {
		return map[string]string{EnvURL: "smtp://127.0.0.1:2525", EnvFrom: "alerts@example.org"}[k]
	}, "")
	if !n.On() || n.from != "alerts@example.org" {
		t.Fatalf("on %v from %q: %s", n.On(), n.from, n.Setup())
	}
}

func TestRefusesToSendInTheClear(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	s.NoStartTLS = true
	n, _ := notifierFor(t, s, "smtp://user:pw-fake@127.0.0.1:PORT")
	trust(n, s)
	err := n.Send(context.Background(), "person@example.com", msg)
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err %v, want one that says STARTTLS", err)
	}
	msgs, conns, clear := s.Seen()
	_, _, _ = msgs, conns, clear
	if len(msgs) != 0 || strings.Contains(clear, "pw-fake") || strings.Contains(clear, "AUTH") || strings.Contains(clear, "MAIL") {
		t.Errorf("something was sent in the clear: %q", clear)
	}
}

func TestPasswordNeverInAnError(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	n, _ := notifierFor(t, s, "smtp://user:wrong-pw-secret@127.0.0.1:PORT")
	trust(n, s)
	err := n.Send(context.Background(), "person@example.com", msg)
	if err == nil {
		t.Fatal("a refused sign-in sent mail")
	}
	for _, bad := range []string{"wrong-pw-secret", "127.0.0.1"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("the error shows %q: %v", bad, err)
		}
	}
	if !strings.Contains(err.Error(), "user name or password") {
		t.Errorf("err %v doesn't say what was refused", err)
	}
	msgs, conns, clear := s.Seen()
	_, _, _ = msgs, conns, clear
	if len(msgs) != 0 {
		t.Error("a refused sign-in still sent mail")
	}
}

func TestUntrustedCertificateSendsNothing(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	n, _ := notifierFor(t, s, "smtp://user:pw-fake@127.0.0.1:PORT") // no trust: certificate check fails
	n.Timeout = 5 * time.Second
	err := n.Send(context.Background(), "person@example.com", msg)
	if err == nil || strings.Contains(err.Error(), "pw-fake") {
		t.Fatalf("err %v", err)
	}
	msgs, conns, clear := s.Seen()
	_, _, _ = msgs, conns, clear
	if len(msgs) != 0 || strings.Contains(clear, "pw-fake") {
		t.Error("mail or password went out over a connection that wasn't verified")
	}
}

func TestHeaderInjectionRefused(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	n, _ := notifierFor(t, s, "smtp://user:pw-fake@127.0.0.1:PORT")
	trust(n, s)
	cases := map[string]struct {
		to string
		m  notifier.Message
	}{
		"subject LF":    {"a@example.com", notifier.Message{Subject: "hi\nBcc: x@example.com", Body: "b"}},
		"subject CR":    {"a@example.com", notifier.Message{Subject: "hi\rBcc: x@example.com", Body: "b"}},
		"address LF":    {"a@example.com\nBcc: x@example.com", msg},
		"address CRLF":  {"a@example.com\r\nRCPT TO:<x@example.com>", msg},
		"two addresses": {"a@example.com,x@example.com", msg},
		"a name":        {"Name <a@example.com>", msg},
		"no subject":    {"a@example.com", notifier.Message{Body: "b"}},
	}
	for name, c := range cases {
		if err := n.Send(context.Background(), c.to, c.m); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	msgs, conns, clear := s.Seen()
	_, _, _ = msgs, conns, clear
	if conns != 0 {
		t.Errorf("a refused message still opened %d connections", conns)
	}
}

func TestBodyLineBreaksAndDots(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	n, _ := notifierFor(t, s, "smtp://127.0.0.1:PORT")
	trust(n, s)
	if err := n.Send(context.Background(), "a@example.com", notifier.Message{Subject: "s", Body: "one\n.\ntwo\r\nthree\n\n"}); err != nil {
		t.Fatal(err)
	}
	msgs, conns, clear := s.Seen()
	_, _, _ = msgs, conns, clear
	if !strings.HasSuffix(msgs[0], "one\r\n..\r\ntwo\r\nthree\r\n") {
		t.Errorf("body: %q", msgs[0])
	}
}

func TestOneConnectionPerSend(t *testing.T) {
	t.Parallel()
	s := newFake(t)
	n, _ := notifierFor(t, s, "smtp://user:pw-fake@127.0.0.1:PORT")
	trust(n, s)
	for i := 0; i < 2; i++ {
		if err := n.Send(context.Background(), "a@example.com", msg); err != nil {
			t.Fatal(err)
		}
	}
	msgs, conns, clear := s.Seen()
	_, _, _ = msgs, conns, clear
	if conns != 2 || len(msgs) != 2 {
		t.Errorf("%d connections, %d messages for 2 sends", conns, len(msgs))
	}
}

func TestOffUntilSetUp(t *testing.T) {
	t.Parallel()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cases := map[string]map[string]string{
		"unset":     {},
		"https":     {EnvURL: "https://mail.example.com"},
		"no host":   {EnvURL: "smtp://:587"},
		"bad port":  {EnvURL: "smtp://u:secretpw@mail.example.com:99999"},
		"garbage":   {EnvURL: "smtp://u:secretpw@ma il:%zz"},
		"a path":    {EnvURL: "smtp://mail.example.com/x"},
		"bad from":  {EnvURL: "smtp://mail.example.com", EnvFrom: "x@example.com\nBcc: y@example.com"},
		"name from": {EnvURL: "smtp://mail.example.com", EnvFrom: "Me <me@example.com>"},
	}
	for name, m := range cases {
		n := New(env(m), "h.example.com")
		if n.On() || n.Setup() == "" {
			t.Errorf("%s: on", name)
			continue
		}
		if strings.Contains(n.Setup(), "secretpw") {
			t.Errorf("%s: setup line shows the password: %s", name, n.Setup())
		}
		if err := n.Send(context.Background(), "a@example.com", msg); err == nil || strings.Contains(err.Error(), "secretpw") {
			t.Errorf("%s: send err %v", name, err)
		}
	}
	if got := New(env(nil), "h").Setup(); !strings.Contains(got, "Email isn't set up on this server") || !strings.Contains(got, EnvURL) {
		t.Errorf("unset line: %q", got)
	}
	if _, ok := notifier.Registry.Lookup(Name); !ok {
		t.Error("not registered")
	}
	if !strings.Contains(New(env(map[string]string{EnvURL: "smtp://mail.example.com"}), "").from, "@") {
		t.Error("no default From")
	}
}

func TestConformance(t *testing.T) {
	t.Parallel()
	spec := (&Notifier{}).Spec()
	integrationtest.RunTCP(t, spec, func(t *testing.T, f *integrationtest.TCPFake) integrationtest.Call {
		s := newFake(t)
		s.Password = f.Secret
		f.Serve = s.Serve
		n := New(func(k string) string {
			if k == EnvURL {
				return "smtp://user:" + f.Secret + "@" + f.Addr
			}
			return ""
		}, "mergepace.example.com")
		trust(n, s)
		n.Timeout, n.Health, n.Now = f.Timeout, f.Health, f.Now
		return func(ctx context.Context) (string, error) {
			return "", n.Send(ctx, "a@example.com", msg)
		}
	})
}
