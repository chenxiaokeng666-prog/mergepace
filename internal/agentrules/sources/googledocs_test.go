package sources_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules/sources"
	"github.com/mergepace/mergepace/internal/agentrules/sources/sourcetest"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/integrationtest"
)

const (
	docA = "1AbCdEfGhIjKlMnOpQrStUvWxYz0123"
	docB = "1ZyXwVuTsRqPoNmLkJiHgFeDcBa9876"
)

var (
	keyOnce sync.Once
	keyPEM  string
)

// serviceAccount is the key file Google gives, with a key made once for the
// whole test run; keyID is a recognisable word the tests check never leaks.
func serviceAccount(t *testing.T, keyID string) string {
	t.Helper()
	keyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		der, _ := x509.MarshalPKCS8PrivateKey(k)
		keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	})
	b, _ := json.Marshal(map[string]string{"type": "service_account", "client_email": "reader@proj.iam.example", "private_key": keyPEM, "private_key_id": keyID})
	return string(b)
}

func newGoogle(t *testing.T, f *integrationtest.Fake) *sources.GoogleDocs {
	t.Helper()
	g, err := sources.NewGoogleDocs(map[string]string{sources.GoogleDocsKey: serviceAccount(t, f.Secret)}, f.Client)
	if err != nil {
		t.Fatal(err)
	}
	g.APIURL, g.TokenURL = f.URL, f.URL+"/token"
	// The kit counts one request per call: signing in is tested apart.
	g.UseToken("tok", time.Now().Add(time.Hour))
	return g
}

// googleAnswer plays both Google endpoints with one body: the token and the
// document in one JSON object, whose revision follows the text.
func googleAnswer(title, text string) []byte {
	b, _ := json.Marshal(map[string]any{
		"access_token": "tok", "expires_in": 3600, "title": title, "revisionId": "rev-" + sources.VersionOf(text)[:12],
		"body": map[string]any{"content": []any{
			map[string]any{"paragraph": map[string]any{"paragraphStyle": map[string]string{"namedStyleType": "NORMAL_TEXT"},
				"elements": []any{map[string]any{"textRun": map[string]string{"content": text + "\n"}}}}},
		}},
	})
	return b
}

func TestGoogleDocsConformance(t *testing.T) {
	t.Parallel()
	sourcetest.Run(t, sourcetest.Fixture{
		Bad: []string{"", "not an address", "short", "http://docs.google.com/document/d/" + docA + "/edit",
			"https://example.com/document/d/" + docA + "/edit", "https://docs.google.com/spreadsheets/d/" + docA + "/edit"},
		New: func(t *testing.T, f *integrationtest.Fake) sourcetest.Setup {
			return sourcetest.Setup{
				Source:  newGoogle(t, f),
				Address: "https://docs.google.com/document/d/" + docA + "/edit",
				Render: func(text string) (string, []byte) {
					return "application/json", googleAnswer("Handbook", text)
				},
			}
		},
	})
}

func TestGoogleDocsRegistered(t *testing.T) {
	t.Parallel()
	src, ok := sources.Default.Lookup("googledocs")
	if !ok {
		t.Fatal("the Google Docs source isn't registered")
	}
	spec := src.Spec()
	if err := spec.Check(); err != nil {
		t.Fatal(err)
	}
	if spec.Title != "Google Docs" || len(spec.Secrets) != 1 || len(spec.Scope) != 1 {
		t.Errorf("spec %+v", spec)
	}
	if _, err := sources.Fetch(context.Background(), src, docA); err == nil || !strings.Contains(err.Error(), "connect") {
		t.Errorf("an unconnected source: err %v, want one saying to connect", err)
	}
}

func TestGoogleDocsAddresses(t *testing.T) {
	t.Parallel()
	g := &sources.GoogleDocs{}
	for _, a := range []string{docA, " " + docA + " ", "https://docs.google.com/document/d/" + docA + "/edit?tab=t.0", "https://docs.google.com/document/u/1/d/" + docA} {
		if err := g.Check(a); err != nil {
			t.Errorf("Check(%q) = %v", a, err)
		}
	}
	err := g.Check("https://docs.google.com/presentation/d/" + docA + "/edit")
	if err == nil || !strings.Contains(err.Error(), "Sheets or Slides") {
		t.Errorf("a Slides address: %v", err)
	}
}

func TestNewGoogleDocsBadKey(t *testing.T) {
	t.Parallel()
	for _, k := range []string{"", "not json", `{"type":"service_account","client_email":"a@b","private_key":"SECRETPEM"}`, `{"type":"authorized_user"}`} {
		_, err := sources.NewGoogleDocs(map[string]string{sources.GoogleDocsKey: k}, nil)
		if err == nil || strings.Contains(err.Error(), "SECRETPEM") || !strings.Contains(err.Error(), "make a new key") {
			t.Errorf("key %q: err %v", k, err)
		}
	}
	if _, err := sources.NewGoogleDocs(map[string]string{"other": "x"}, nil); err == nil {
		t.Error("an unknown secret was accepted")
	}
}

// The conversion keeps headings, lists and tables, and drops images and the
// rest.
func TestGoogleDocsMarkdown(t *testing.T) {
	t.Parallel()
	f := integrationtest.Start(t, (&sources.GoogleDocs{}).Spec())
	para := func(style, text string, bullet map[string]any) map[string]any {
		p := map[string]any{"paragraphStyle": map[string]string{"namedStyleType": style},
			"elements": []any{map[string]any{"textRun": map[string]string{"content": text}}, map[string]any{"inlineObjectElement": map[string]string{"inlineObjectId": "img"}}}}
		if bullet != nil {
			p["bullet"] = bullet
		}
		return map[string]any{"paragraph": p}
	}
	cell := func(text string) map[string]any {
		return map[string]any{"content": []any{para("NORMAL_TEXT", text, nil)}}
	}
	f.Serve(func(w http.ResponseWriter, r *http.Request) {
		doc := map[string]any{
			"access_token": "tok", "title": " Team rules ", "revisionId": "r42",
			"lists": map[string]any{
				"ul": map[string]any{"listProperties": map[string]any{"nestingLevels": []any{map[string]string{"glyphSymbol": "●"}}}},
				"ol": map[string]any{"listProperties": map[string]any{"nestingLevels": []any{map[string]string{"glyphType": "DECIMAL"}}}},
			},
			"body": map[string]any{"content": []any{
				map[string]any{"sectionBreak": map[string]any{}},
				para("TITLE", "Rules\n", nil),
				para("HEADING_2", "Reviews\n", nil),
				para("NORMAL_TEXT", "Be  kind.\n", nil),
				para("NORMAL_TEXT", "\n", nil),
				para("NORMAL_TEXT", "First\n", map[string]any{"listId": "ul"}),
				para("NORMAL_TEXT", "Second\n", map[string]any{"listId": "ul", "nestingLevel": 1}),
				para("NORMAL_TEXT", "Step\n", map[string]any{"listId": "ol"}),
				map[string]any{"table": map[string]any{"tableRows": []any{
					map[string]any{"tableCells": []any{cell("Who\n"), cell("What\n")}},
					map[string]any{"tableCells": []any{cell("a|b\n"), cell("c\n")}},
				}}},
			}},
		}
		json.NewEncoder(w).Encode(doc)
	})
	g, err := sources.NewGoogleDocs(map[string]string{sources.GoogleDocsKey: serviceAccount(t, "kid")}, f.Client)
	if err != nil {
		t.Fatal(err)
	}
	g.APIURL, g.TokenURL = f.URL, f.URL+"/token"
	d, err := sources.Fetch(context.Background(), g, docA)
	if err != nil {
		t.Fatal(err)
	}
	want := "# Rules\n\n## Reviews\n\nBe kind.\n\n- First\n  - Second\n1. Step\n\n| Who | What |\n| --- | --- |\n| a\\|b | c |"
	if d.Text != want {
		t.Errorf("text:\n%q\nwant:\n%q", d.Text, want)
	}
	if d.Title != "Team rules" || d.Version != "r42" {
		t.Errorf("title %q, version %q: want the document's title and its revision ID", d.Title, d.Version)
	}
}

// One sign-in serves many reads, and a document outside the connection's
// scope is never asked for.
func TestGoogleDocsScopeAndToken(t *testing.T) {
	t.Parallel()
	f := integrationtest.Start(t, (&sources.GoogleDocs{}).Spec())
	var tokens, docs atomic.Int32
	f.Serve(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			tokens.Add(1)
		} else {
			docs.Add(1)
			if r.Header.Get("Authorization") != "Bearer tok" {
				http.Error(w, "no", http.StatusUnauthorized)
				return
			}
		}
		w.Write(googleAnswer("T", "hello"))
	})
	g, err := sources.NewGoogleDocs(map[string]string{sources.GoogleDocsKey: serviceAccount(t, "kid")}, f.Client)
	if err != nil {
		t.Fatal(err)
	}
	g.APIURL, g.TokenURL = f.URL, f.URL+"/token"
	guard := &integration.Guard{Spec: g.Spec(), Scope: map[string]string{sources.GoogleDocsScope: docA + "\n"}, Test: true}
	ctx := integration.WithGuard(context.Background(), guard)

	for i := 0; i < 2; i++ {
		if _, err := sources.Fetch(ctx, g, docA); err != nil {
			t.Fatal(err)
		}
	}
	if tokens.Load() != 1 || docs.Load() != 2 {
		t.Errorf("%d sign-ins and %d reads, want 1 and 2", tokens.Load(), docs.Load())
	}
	before := docs.Load()
	if _, err := sources.Fetch(ctx, g, docB); !errors.Is(err, integration.ErrOutOfScope) || docs.Load() != before {
		t.Errorf("a document outside the scope: err %v, %d reads sent", err, docs.Load()-before)
	}
	// A fresh connection that may reach only docA doesn't sign in for docB.
	g2, _ := sources.NewGoogleDocs(map[string]string{sources.GoogleDocsKey: serviceAccount(t, "kid")}, f.Client)
	g2.APIURL, g2.TokenURL = f.URL, f.URL+"/token"
	t0 := tokens.Load()
	if _, err := sources.Fetch(ctx, g2, docB); !errors.Is(err, integration.ErrOutOfScope) || tokens.Load() != t0 {
		t.Errorf("sign-in for a document outside the scope: err %v, %d sign-ins", err, tokens.Load()-t0)
	}
}

// A document that isn't shared says how to share it, with nothing of
// Google's answer.
func TestGoogleDocsNotShared(t *testing.T) {
	t.Parallel()
	f := integrationtest.Start(t, (&sources.GoogleDocs{}).Spec())
	f.Serve(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/token") {
			w.Write(googleAnswer("T", "x"))
			return
		}
		http.Error(w, "GOOGLEBODY", http.StatusNotFound)
	})
	g, _ := sources.NewGoogleDocs(map[string]string{sources.GoogleDocsKey: serviceAccount(t, "kid")}, f.Client)
	g.APIURL, g.TokenURL = f.URL, f.URL+"/token"
	_, err := sources.Fetch(context.Background(), g, docA)
	if err == nil || !strings.Contains(err.Error(), "Share it with reader@proj.iam.example") || strings.Contains(err.Error(), "GOOGLEBODY") {
		t.Errorf("err %v", err)
	}
}
