// Package mcp serves Mergepace's tools over the Model Context Protocol
// (Streamable HTTP transport, JSON responses, no sessions), so an agent in
// Claude or any MCP client can ask for its next task directly.
//
// It speaks both eras of the protocol on one endpoint: the stateless
// revision (2026-07-28: version, client info and capabilities on every
// request, no initialize) and the earlier ones that open with initialize.
package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Modern are the stateless versions this server speaks, newest first.
var Modern = []string{"2026-07-28"}

// Versions are the versions that open with initialize, newest first.
var Versions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

// Error codes the stateless revision defines.
const (
	codeHeaderMismatch      = -32020
	codeUnsupportedProtocol = -32022
)

const (
	metaVersion = "io.modelcontextprotocol/protocolVersion"
	metaCaps    = "io.modelcontextprotocol/clientCapabilities"
	metaServer  = "io.modelcontextprotocol/serverInfo"
)

// Tool is one callable tool.
type Tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	// Annotations hint how the tool behaves (read-only, idempotent...).
	Annotations map[string]any `json:"annotations,omitempty"`
	// Call runs the tool. Its result is returned to the client as JSON
	// text. An error whose message is meant for the agent (UserError)
	// becomes a tool error; other errors become a generic tool error.
	Call func(ctx context.Context, args json.RawMessage) (any, error) `json:"-"`
}

// UserError is a tool failure the agent should read and act on.
type UserError struct{ Msg string }

func (e *UserError) Error() string { return e.Msg }

// Server answers MCP requests.
type Server struct {
	Name, Version, Instructions string
	// Tools returns the tools for this request (they may depend on who is
	// calling).
	Tools func(r *http.Request) []Tool
	// OnError records unexpected tool errors.
	OnError func(tool string, err error)
	// OnReject records a request refused before it reached a method, with
	// the protocol version it asked for (no body or secrets).
	OnReject func(status int, reason, version string)
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// ServeHTTP handles POST (requests and notifications). GET is refused with
// 405: this server never streams.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
	case http.MethodDelete:
		w.WriteHeader(http.StatusMethodNotAllowed) // no sessions to end
		return
	default:
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	hv := r.Header.Get("MCP-Protocol-Version")
	if hv != "" && !known(hv) && !isModern(hv) {
		s.reject(w, http.StatusBadRequest, nil, &rpcError{codeUnsupportedProtocol, "Unsupported protocol version",
			map[string]any{"supported": append(append([]string{}, Modern...), Versions...), "requested": hv}}, hv)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		s.reject(w, http.StatusRequestEntityTooLarge, nil, &rpcError{Code: -32600, Message: "Request too large."}, hv)
		return
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		s.reject(w, http.StatusBadRequest, nil, &rpcError{Code: -32700, Message: "Send one JSON-RPC 2.0 message."}, hv)
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		s.reject(w, http.StatusBadRequest, nil, &rpcError{Code: -32600, Message: "Not a JSON-RPC 2.0 request."}, hv)
		return
	}
	meta := metaOf(req.Params)
	if isModern(hv) || meta[metaVersion] != nil {
		s.serveModern(w, r, req, meta, hv)
		return
	}
	if len(req.ID) == 0 { // a notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	res, rerr := s.handle(r, req)
	out := response{JSONRPC: "2.0", ID: req.ID}
	if rerr != nil {
		out.Error = rerr
	} else {
		out.Result = res
	}
	writeRPC(w, http.StatusOK, out)
}

func (s *Server) handle(r *http.Request, req request) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := Versions[0]
		for _, known := range Versions {
			if p.ProtocolVersion == known {
				v = known
			}
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
			"instructions":    s.Instructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := s.Tools(r)
		if tools == nil {
			tools = []Tool{}
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: -32602, Message: "Invalid params."}
		}
		for _, t := range s.Tools(r) {
			if t.Name != p.Name {
				continue
			}
			args := p.Arguments
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			out, err := t.Call(r.Context(), args)
			if err != nil {
				var ue *UserError
				msg := "Something went wrong on the Mergepace server. Try again in a minute."
				if errors.As(err, &ue) {
					msg = ue.Msg
				} else if s.OnError != nil {
					s.OnError(t.Name, err)
				}
				return toolResult(map[string]string{"error": msg}, true), nil
			}
			return toolResult(out, false), nil
		}
		return nil, &rpcError{Code: -32602, Message: "Unknown tool: " + p.Name}
	}
	return nil, &rpcError{Code: -32601, Message: "Method not found: " + req.Method}
}

// serveModern answers a request of the stateless revision: every request
// says its version and capabilities, and the headers repeat the body.
func (s *Server) serveModern(w http.ResponseWriter, r *http.Request, req request, meta map[string]json.RawMessage, hv string) {
	var pv string
	_ = json.Unmarshal(meta[metaVersion], &pv)
	switch {
	case hv == "":
		s.reject(w, http.StatusBadRequest, req.ID, &rpcError{Code: codeHeaderMismatch, Message: "Header mismatch: MCP-Protocol-Version header is missing."}, pv)
		return
	case pv == "" || meta[metaCaps] == nil:
		s.reject(w, http.StatusBadRequest, req.ID, &rpcError{Code: -32602, Message: "Invalid params: _meta needs " + metaVersion + " and " + metaCaps + "."}, hv)
		return
	case pv != hv:
		s.reject(w, http.StatusBadRequest, req.ID, &rpcError{Code: codeHeaderMismatch, Message: "Header mismatch: MCP-Protocol-Version header value '" + hv + "' does not match body value '" + pv + "'"}, hv)
		return
	case !isModern(pv):
		s.reject(w, http.StatusBadRequest, req.ID, &rpcError{codeUnsupportedProtocol, "Unsupported protocol version",
			map[string]any{"supported": append(append([]string{}, Modern...), Versions...), "requested": pv}}, hv)
		return
	case r.Header.Get("Mcp-Method") != req.Method:
		s.reject(w, http.StatusBadRequest, req.ID, &rpcError{Code: codeHeaderMismatch, Message: "Header mismatch: Mcp-Method header does not match the body's method."}, hv)
		return
	}
	if req.Method == "tools/call" {
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if name, ok := headerValue(r.Header.Get("Mcp-Name")); !ok || name != p.Name {
			s.reject(w, http.StatusBadRequest, req.ID, &rpcError{Code: codeHeaderMismatch, Message: "Header mismatch: Mcp-Name header does not match the body's name."}, hv)
			return
		}
	}
	if len(req.ID) == 0 { // a notification: nothing to answer
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var (
		res  any
		rerr *rpcError
	)
	switch req.Method {
	case "server/discover":
		res = map[string]any{
			"supportedVersions": append(append([]string{}, Modern...), Versions...),
			"capabilities":      map[string]any{"tools": map[string]any{}},
			"instructions":      s.Instructions,
		}
	case "ping", "tools/list", "tools/call":
		res, rerr = s.handle(r, req)
	default:
		s.reject(w, http.StatusNotFound, req.ID, &rpcError{Code: -32601, Message: "Method not found: " + req.Method}, hv)
		return
	}
	out := response{JSONRPC: "2.0", ID: req.ID}
	if rerr != nil {
		out.Error = rerr
	} else {
		m, _ := res.(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		m["resultType"] = "complete"
		m["_meta"] = map[string]any{metaServer: map[string]any{"name": s.Name, "version": s.Version}}
		out.Result = m
	}
	writeRPC(w, http.StatusOK, out)
}

// reject answers with an error before any method runs, and records why.
func (s *Server) reject(w http.ResponseWriter, status int, id json.RawMessage, e *rpcError, version string) {
	if s.OnReject != nil {
		if len(version) > 40 {
			version = version[:40]
		}
		s.OnReject(status, e.Message, version)
	}
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	writeRPC(w, status, response{JSONRPC: "2.0", ID: id, Error: e})
}

// metaOf returns params._meta, or nil.
func metaOf(params json.RawMessage) map[string]json.RawMessage {
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	return p.Meta
}

// headerValue decodes a header that may use the =?base64?...?= form.
func headerValue(v string) (string, bool) {
	if v == "" {
		return "", false
	}
	inner, ok := strings.CutPrefix(v, "=?base64?")
	if !ok {
		return v, true
	}
	inner, ok = strings.CutSuffix(inner, "?=")
	if !ok {
		return "", false
	}
	b, err := base64.StdEncoding.DecodeString(inner)
	if err != nil {
		return "", false
	}
	return string(b), true
}

func isModern(v string) bool {
	for _, k := range Modern {
		if k == v {
			return true
		}
	}
	return false
}

func known(v string) bool {
	for _, k := range Versions {
		if k == v {
			return true
		}
	}
	return false
}

func toolResult(v any, isErr bool) map[string]any {
	b, _ := json.Marshal(v)
	// Tools return JSON objects, which clients may also read as structured
	// content.
	return map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}, "isError": isErr, "structuredContent": v}
}

func writeRPC(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
