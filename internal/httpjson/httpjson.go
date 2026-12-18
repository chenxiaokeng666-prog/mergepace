// Package httpjson writes JSON answers: the one writer the API and the
// sign-in server share.
package httpjson

import (
	"encoding/json"
	"net/http"
)

// Write answers with code and v as compact JSON.
func Write(w http.ResponseWriter, code int, v any) { write(w, code, v, "") }

// WriteIndented answers with code and v as JSON indented by two spaces, for
// answers people read.
func WriteIndented(w http.ResponseWriter, code int, v any) { write(w, code, v, "  ") }

func write(w http.ResponseWriter, code int, v any, indent string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", indent)
	_ = enc.Encode(v)
}
