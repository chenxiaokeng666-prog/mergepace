package main

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
)

// Headers over 64 KB are refused; ordinary requests pass.
func TestNewHTTPServerRefusesBigHeaders(t *testing.T) {
	t.Parallel()
	srv := newHTTPServer("", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	// Serve the real server, so all its settings count.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	// Serve ends with http.ErrServerClosed once the server is closed; any
	// other error means it didn't serve what the test asked.
	defer func() {
		srv.Close()
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("serve: %v", err)
		}
	}()
	base := "http://" + ln.Addr().String()
	if srv.MaxHeaderBytes != 64<<10 {
		t.Fatalf("MaxHeaderBytes = %d, want 64 KB", srv.MaxHeaderBytes)
	}
	for _, tc := range []struct {
		size int
		want int
	}{{1 << 10, http.StatusOK}, {128 << 10, http.StatusRequestHeaderFieldsTooLarge}} {
		req, _ := http.NewRequest("GET", base, nil)
		req.Header.Set("X-Big", strings.Repeat("a", tc.size))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%d-byte header: %d, want %d", tc.size, resp.StatusCode, tc.want)
		}
	}
}
