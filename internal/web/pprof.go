package web

import (
	"crypto/subtle"
	"fmt"
	"math"
	"net/http"
	"net/http/pprof"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

// Profiling (/debug/pprof/): Go's CPU, heap, goroutine and allocation
// profiles, and /debug/pprof/stats, a small JSON of the runtime's numbers,
// so a busy server can be looked at where it runs (docs/hosting.md,
// "Profiling the server"). Only MERGEPACE_DEBUG_TOKEN (Server.DebugToken)
// opens them, and it opens nothing else (compared in constant time,
// failures counted like the API's); with no such token they answer 404, as
// if they weren't there. The handlers
// are on the server's own mux, never on http.DefaultServeMux, and
// /debug/pprof/cmdline isn't served: the command line can carry settings.

// pprofPrefix is where the profiles are.
const pprofPrefix = "/debug/pprof/"

// pprofRoutes adds the profiling addresses to mux.
func (s *Server) pprofRoutes(mux *http.ServeMux) {
	mux.Handle("GET "+pprofPrefix+"stats", s.pprofAuth(http.HandlerFunc(s.runtimeStats)))
	mux.Handle("GET "+pprofPrefix+"profile", s.pprofAuth(http.HandlerFunc(pprof.Profile)))
	mux.Handle("GET "+pprofPrefix+"trace", s.pprofAuth(http.HandlerFunc(pprof.Trace)))
	mux.Handle("GET "+pprofPrefix+"symbol", s.pprofAuth(http.HandlerFunc(pprof.Symbol)))
	mux.Handle("POST "+pprofPrefix+"symbol", s.pprofAuth(http.HandlerFunc(pprof.Symbol)))
	mux.Handle("GET "+pprofPrefix+"cmdline", s.pprofAuth(http.NotFoundHandler()))
	// The list and the named profiles: heap, goroutine, allocs, block,
	// mutex, threadcreate.
	mux.Handle("GET "+pprofPrefix, s.pprofAuth(http.HandlerFunc(pprof.Index)))
	mux.Handle("GET /debug/pprof", s.pprofAuth(http.RedirectHandler(pprofPrefix, http.StatusMovedPermanently)))
}

// pprofAuth lets h answer only requests with the debug token as
// "Authorization: Bearer <token>". Without a token set on the server the
// addresses answer 404. An address with too many failed sign-ins isn't
// checked at all (ratelimit.go), and a wrong token counts as one.
func (s *Server) pprofAuth(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.DebugToken == "" {
			writeErr(w, http.StatusNotFound, "Profiling is off on this server. Set MERGEPACE_DEBUG_TOKEN to turn it on.")
			return
		}
		if s.failsBlocked(w, r) {
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.DebugToken)) != 1 {
			s.apiFailed(w, r, http.StatusUnauthorized, "Profiling needs the server's debug key (MERGEPACE_DEBUG_TOKEN) as \"Authorization: Bearer <key>\".")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

// pprofPath says whether r is for a profiling address. Their answers
// aren't counted as server errors (errcount.go): a profile that fails
// says nothing about the server's health.
func pprofPath(r *http.Request) bool {
	return r.URL.Path == "/debug/pprof" || strings.HasPrefix(r.URL.Path, pprofPrefix)
}

// runtimeStatsJSON is /debug/pprof/stats's answer.
type runtimeStatsJSON struct {
	Goroutines   int    `json:"goroutines"`
	HeapInUse    uint64 `json:"heap_in_use_bytes"`
	HeapAlloc    uint64 `json:"heap_alloc_bytes"`
	HeapObjects  uint64 `json:"heap_objects"`
	Sys          uint64 `json:"sys_bytes"`
	GCCount      uint32 `json:"gc_count"`
	GCPauseTotal string `json:"gc_pause_total"`
	GCCPU        string `json:"gc_cpu_fraction"`
	// MemoryLimit is GOMEMLIMIT in bytes, or -1 when none is set.
	MemoryLimit int64  `json:"gomemlimit_bytes"`
	GOMAXPROCS  int    `json:"gomaxprocs"`
	NumCPU      int    `json:"num_cpu"`
	GoVersion   string `json:"go_version"`
}

// runtimeStats answers the runtime's numbers as JSON.
func (s *Server) runtimeStats(w http.ResponseWriter, _ *http.Request) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	limit := debug.SetMemoryLimit(-1) // -1 only reads it
	if limit == math.MaxInt64 {
		limit = -1
	}
	writeJSON(w, http.StatusOK, runtimeStatsJSON{
		Goroutines:   runtime.NumGoroutine(),
		HeapInUse:    m.HeapInuse,
		HeapAlloc:    m.HeapAlloc,
		HeapObjects:  m.HeapObjects,
		Sys:          m.Sys,
		GCCount:      m.NumGC,
		GCPauseTotal: time.Duration(m.PauseTotalNs).String(),
		GCCPU:        fmt.Sprintf("%.2f%%", m.GCCPUFraction*100),
		MemoryLimit:  limit,
		GOMAXPROCS:   runtime.GOMAXPROCS(0),
		NumCPU:       runtime.NumCPU(),
		GoVersion:    runtime.Version(),
	})
}
