package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func server() *httptest.Server {
	s := &Server{Name: "t", Version: "1", Tools: func(*http.Request) []Tool {
		return []Tool{
			{Name: "ok", Description: "d", InputSchema: map[string]any{"type": "object"}, Call: func(context.Context, json.RawMessage) (any, error) {
				return map[string]string{"a": "b"}, nil
			}},
			{Name: "user", Description: "d", InputSchema: map[string]any{"type": "object"}, Call: func(context.Context, json.RawMessage) (any, error) {
				return nil, &UserError{Msg: "do this instead"}
			}},
			{Name: "boom", Description: "d", InputSchema: map[string]any{"type": "object"}, Call: func(context.Context, json.RawMessage) (any, error) {
				return nil, errors.New("secret internal detail")
			}},
		}
	}}
	return httptest.NewServer(s)
}

func post(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		b.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, b.String()
}

func TestProtocol(t *testing.T) {
	srv := server()
	defer srv.Close()
	cases := []struct {
		body string
		code int
		has  string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`, 200, `"protocolVersion":"2025-11-25"`},
		{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202, ``},
		{`{"jsonrpc":"2.0","id":2,"method":"nope"}`, 200, `-32601`},
		{`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, 400, `-32700`},
		{`{"jsonrpc":"1.0","id":1,"method":"ping"}`, 400, `-32600`},
		{`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ok"}}`, 200, `"isError":false`},
		{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"user"}}`, 200, `do this instead`},
		{`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"missing"}}`, 200, `Unknown tool`},
	}
	for _, c := range cases {
		code, body := post(t, srv.URL, c.body)
		if code != c.code || !strings.Contains(body, c.has) {
			t.Errorf("%s: %d %s", c.body, code, body)
		}
	}
	if _, body := post(t, srv.URL, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"boom"}}`); strings.Contains(body, "secret internal detail") || !strings.Contains(body, `"isError":true`) {
		t.Errorf("internal error leaked or not flagged: %s", body)
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Header.Set("MCP-Protocol-Version", "1999-01-01")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown protocol header: %d, want 400", resp.StatusCode)
	}
	resp, _ := http.Get(srv.URL)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d, want 405", resp.StatusCode)
	}
}

func modern(t *testing.T, url string, headers map[string]string, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

func TestStateless(t *testing.T) {
	t.Parallel()
	srv := server()
	defer srv.Close()
	v := "2026-07-28"
	cases := []struct {
		name    string
		headers map[string]string
		body    string
		code    int
		has     string
	}{
		{"discover", map[string]string{"MCP-Protocol-Version": v, "Mcp-Method": "server/discover"},
			`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}`, 200, `"supportedVersions":["2026-07-28","2025-11-25"`},
		{"list", map[string]string{"MCP-Protocol-Version": v, "Mcp-Method": "tools/list"},
			`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{` + meta + `}}`, 200, `"resultType":"complete"`},
		{"call", map[string]string{"MCP-Protocol-Version": v, "Mcp-Method": "tools/call", "Mcp-Name": "ok"},
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ok",` + meta + `}}`, 200, `"isError":false`},
		{"call base64 name", map[string]string{"MCP-Protocol-Version": v, "Mcp-Method": "tools/call", "Mcp-Name": "=?base64?b2s=?="},
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ok",` + meta + `}}`, 200, `"isError":false`},
		{"name mismatch", map[string]string{"MCP-Protocol-Version": v, "Mcp-Method": "tools/call", "Mcp-Name": "user"},
			`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"ok",` + meta + `}}`, 400, `-32020`},
		{"method missing", map[string]string{"MCP-Protocol-Version": v},
			`{"jsonrpc":"2.0","id":6,"method":"tools/list","params":{` + meta + `}}`, 400, `-32020`},
		{"version header missing", nil,
			`{"jsonrpc":"2.0","id":7,"method":"tools/list","params":{` + meta + `}}`, 400, `-32020`},
		{"meta missing", map[string]string{"MCP-Protocol-Version": v, "Mcp-Method": "tools/list"},
			`{"jsonrpc":"2.0","id":8,"method":"tools/list"}`, 400, `-32602`},
		{"unknown method", map[string]string{"MCP-Protocol-Version": v, "Mcp-Method": "initialize"},
			`{"jsonrpc":"2.0","id":9,"method":"initialize","params":{` + meta + `}}`, 404, `-32601`},
		{"unknown version", map[string]string{"MCP-Protocol-Version": "2099-01-01", "Mcp-Method": "tools/list"},
			`{"jsonrpc":"2.0","id":10,"method":"tools/list"}`, 400, `"requested":"2099-01-01"`},
	}
	for _, c := range cases {
		code, body := modern(t, srv.URL, c.headers, c.body)
		if code != c.code || !strings.Contains(body, c.has) {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	// The unknown-version error is the modern one, so clients retry with a
	// listed version instead of falling back.
	if _, body := modern(t, srv.URL, map[string]string{"MCP-Protocol-Version": "2099-01-01"}, `{}`); !strings.Contains(body, `-32022`) {
		t.Errorf("unknown version: %s", body)
	}
}

func TestOnReject(t *testing.T) {
	t.Parallel()
	var got []string
	s := &Server{Name: "t", Version: "1", Tools: func(*http.Request) []Tool { return nil },
		OnReject: func(status int, reason, version string) { got = append(got, version) }}
	srv := httptest.NewServer(s)
	defer srv.Close()
	modern(t, srv.URL, map[string]string{"MCP-Protocol-Version": "2099-01-01"}, `{}`)
	if len(got) != 1 || got[0] != "2099-01-01" {
		t.Errorf("OnReject: %v", got)
	}
}

func TestToolResultCompact(t *testing.T) {
	t.Parallel()
	in := map[string]any{"a": 1, "b": []string{"x", "y"}, "c": map[string]any{"d": true}}
	res := toolResult(in, false)
	text := res["content"].([]map[string]any)[0]["text"].(string)
	if strings.ContainsAny(text, "\n\t") || strings.Contains(text, "  ") || strings.Contains(text, ": ") {
		t.Fatalf("answer text is indented: %q", text)
	}
	var back map[string]any
	if err := json.Unmarshal([]byte(text), &back); err != nil {
		t.Fatalf("answer text doesn't parse: %v", err)
	}
	if back["a"] != float64(1) {
		t.Fatalf("parsed text lost a value: %v", back)
	}
	// structuredContent is encoded by the response writer, which is compact.
	var buf strings.Builder
	if err := json.NewEncoder(&buf).Encode(res); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "\n  ") {
		t.Fatalf("whole answer is indented: %q", buf.String())
	}
}
