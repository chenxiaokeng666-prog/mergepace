package httpjson

import (
	"net/http/httptest"
	"testing"
)

func TestWrite(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		write func(w *httptest.ResponseRecorder)
		want  string
	}{
		"compact":  {func(w *httptest.ResponseRecorder) { Write(w, 201, map[string]int{"a": 1}) }, "{\"a\":1}\n"},
		"indented": {func(w *httptest.ResponseRecorder) { WriteIndented(w, 201, map[string]int{"a": 1}) }, "{\n  \"a\": 1\n}\n"},
	} {
		w := httptest.NewRecorder()
		c.write(w)
		if w.Code != 201 || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != c.want {
			t.Errorf("%s: got %d %q %q", name, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
}
