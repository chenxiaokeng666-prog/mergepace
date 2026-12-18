//go:build loadtest

package web

// Load test for waiting workers (#469): go test -tags loadtest -run
// TestWaitLoad ./internal/web. 10,000 waits over 1,000 repositories on one
// server copy, each answered within the wait length; prints memory, CPU
// time and requests a second.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/store"
)

func TestWaitLoad(t *testing.T) {
	t.Parallel()

	const waits, repos = 10000, 1000
	app, srv, _ := workHubServer(t)
	app.WaitLength = 2 * time.Second
	now := time.Now()
	tokens := make([]string, waits)
	for i := range tokens {
		repo := fmt.Sprintf("acme/r%d", i%repos)
		tok, c, err := app.Tokens.MakeWorker([]string{repo}, "builder", "", 0, now)
		if err != nil {
			t.Fatal(err)
		}
		app.Issued.Add(c, now)
		tokens[i] = tok
	}
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: waits, MaxConnsPerHost: 0,
		DialContext: (&net.Dialer{Timeout: 30 * time.Second}).DialContext}, Timeout: time.Minute}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var ru0, ru1 syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
	start := time.Now()
	var ok, failed atomic.Int64
	var peak atomic.Int64
	var wg sync.WaitGroup
	for _, tok := range tokens {
		wg.Add(1)
		go func(tok string) {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			resp, err := client.Do(req)
			if err != nil || resp.StatusCode != http.StatusOK {
				failed.Add(1)
				if resp != nil {
					resp.Body.Close()
				}
				return
			}
			resp.Body.Close()
			ok.Add(1)
		}(tok)
	}
	allDone := make(chan struct{})
	sampled := make(chan struct{})
	go func() { // samples the open waits until every client has its answer
		defer close(sampled)
		for {
			app.hub.mu.Lock()
			n := int64(len(app.hub.waiting))
			app.hub.mu.Unlock()
			if n > peak.Load() {
				peak.Store(n)
			}
			select {
			case <-allDone:
				return
			default:
				runtime.Gosched()
			}
		}
	}()
	wg.Wait()
	close(allDone)
	<-sampled
	took := time.Since(start)
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
	runtime.ReadMemStats(&after)
	cpu := time.Duration(ru1.Utime.Nano()+ru1.Stime.Nano()-ru0.Utime.Nano()-ru0.Stime.Nano()) * time.Nanosecond
	t.Logf("waits %d over %d repositories: %d answered, %d failed, peak %d open at once, %s, %.0f requests/s, CPU %s, heap +%d MB (incl. the test's own client)",
		waits, repos, ok.Load(), failed.Load(), peak.Load(), took.Round(time.Millisecond), float64(waits)/took.Seconds(), cpu.Round(time.Millisecond),
		(int64(after.HeapAlloc)-int64(before.HeapAlloc))>>20)
	if failed.Load() > 0 {
		t.Fatalf("%d waits failed", failed.Load())
	}
	_ = agenttoken.Prefix
}

// TestWaitLoadSlots is the same with slots (#653): 1,250 worker keys with
// 8 free slots each, 10,000 slots over 125 repositories (80 a repository,
// under the limit of 100). Each worker waits, confirms every start its wait
// carries and waits again; 500 starts are offered while they wait. Every
// start must be confirmed, the slots counted must reach 10,000, and one more
// slot past that is refused (429).
func TestWaitLoadSlots(t *testing.T) {
	t.Parallel()

	const keys, slots, repos, startsPer = 1250, 8, 125, 4
	app, srv, db := workHubServer(t)
	app.WaitLength = 2 * time.Second
	now := time.Now()
	tokens := make([]string, keys)
	for i := range tokens {
		tok, c, err := app.Tokens.MakeWorker([]string{fmt.Sprintf("acme/r%d", i%repos)}, "builder", "", 0, now)
		if err != nil {
			t.Fatal(err)
		}
		app.Issued.Add(c, now)
		tokens[i] = tok
	}
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: keys, MaxConnsPerHost: 0,
		DialContext: (&net.Dialer{Timeout: 30 * time.Second}).DialContext}, Timeout: time.Minute}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var ru0, ru1 syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
	start := time.Now()
	stop := make(chan struct{})
	var waits, failed, acked, multi atomic.Int64
	var wg sync.WaitGroup
	for _, tok := range tokens {
		wg.Add(1)
		go func(tok string) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				req, _ := http.NewRequest(http.MethodGet, srv.URL+fmt.Sprintf("/api/v1/work/wait?slots=%d", slots), nil)
				req.Header.Set("Authorization", "Bearer "+tok)
				resp, err := client.Do(req)
				if err != nil || resp.StatusCode != http.StatusOK {
					failed.Add(1)
					if resp != nil {
						resp.Body.Close()
					}
					return
				}
				var out struct {
					Starts []offer `json:"starts"`
				}
				json.NewDecoder(resp.Body).Decode(&out)
				resp.Body.Close()
				waits.Add(1)
				if len(out.Starts) > 1 {
					multi.Add(1)
				}
				for _, o := range out.Starts {
					body := strings.NewReader(`{"start_id":"` + o.StartID + `"}`)
					req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/work/ack", body)
					req.Header.Set("Authorization", "Bearer "+tok)
					if resp, err := client.Do(req); err == nil {
						if resp.StatusCode == http.StatusOK {
							acked.Add(1)
						}
						resp.Body.Close()
					}
				}
			}
		}(tok)
	}
	slotsNow := func() int {
		app.hub.mu.Lock()
		defer app.hub.mu.Unlock()
		return app.hub.slotsAll
	}
	peak := 0
	waitUntil(t, "every slot to be waiting", func() bool {
		peak = max(peak, slotsNow())
		return peak >= keys*slots
	})
	// One slot more than the copy holds.
	extra, c, _ := app.Tokens.MakeWorker([]string{"acme/extra"}, "builder", "", 0, now)
	app.Issued.Add(c, now)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/work/wait", nil)
	req.Header.Set("Authorization", "Bearer "+extra)
	extraCode := 0
	if resp, err := client.Do(req); err == nil {
		extraCode = resp.StatusCode
		resp.Body.Close()
	}
	offerStart := time.Now()
	ctx := context.Background()
	for r := range repos {
		repo := fmt.Sprintf("acme/r%d", r)
		for j := range startsPer {
			id := fmt.Sprintf("s-%04x%04x", r, j)
			db.AddStart(ctx, launcher.Start{ID: id, Repo: repo, LauncherID: "w", Role: "builder", Reason: "load", At: now, Result: launcher.ResultPending})
			db.OfferStart(ctx, repo, id, "standard", now)
			app.offerStart(ctx, db, db.start(id))
		}
	}
	waitUntil(t, "every start to be confirmed", func() bool {
		app.sweepWorkerStarts(ctx) // as the server's sweep does every 10 s, sooner
		return acked.Load() >= repos*startsPer
	})
	offersTook := time.Since(offerStart)
	close(stop)
	wg.Wait()
	took := time.Since(start)
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
	runtime.ReadMemStats(&after)
	cpu := time.Duration(ru1.Utime.Nano()+ru1.Stime.Nano()-ru0.Utime.Nano()-ru0.Stime.Nano()) * time.Nanosecond
	t.Logf("%d keys × %d slots over %d repositories: peak %d slots waiting, extra wait %d; %d waits answered (%d with several offers), %d failed; %d of %d starts confirmed in %s; %s in all, CPU %s, heap +%d MB (incl. the test's own client)",
		keys, slots, repos, peak, extraCode, waits.Load(), multi.Load(), failed.Load(), acked.Load(), repos*startsPer, offersTook.Round(time.Millisecond),
		took.Round(time.Millisecond), cpu.Round(time.Millisecond), (int64(after.HeapAlloc)-int64(before.HeapAlloc))>>20)
	if peak != keys*slots {
		t.Errorf("peak %d slots waiting, want %d", peak, keys*slots)
	}
	if extraCode != http.StatusTooManyRequests {
		t.Errorf("a wait past %d slots: %d, want 429", waitersMax, extraCode)
	}
	if failed.Load() > 0 {
		t.Errorf("%d waits failed", failed.Load())
	}
	if acked.Load() != repos*startsPer {
		t.Errorf("%d of %d starts confirmed", acked.Load(), repos*startsPer)
	}
}

// TestWaitLoadCopies is the load test on two server copies (#921): go test
// -tags loadtest -run 'TestWaitLoadCopies$' ./internal/web, with
// MERGEPACE_TEST_DATABASE_URL set to a throwaway PostgreSQL (a fresh
// database is made in it). 10,000 waits over 1,000 repositories, half on
// each copy (the even repositories' workers wait on A, the odd ones' on B);
// the waits are recorded in the database (the limits over both copies) and
// each copy listens on work_offer. Then one start per repository is decided
// on the other copy than its workers, so every start crosses copies; each
// worker confirms it on the copy it waits on. It prints the time from start
// decided to start confirmed, the server's CPU and memory. The workers run
// in a second process (this test binary again, TestWaitLoadCopiesWorkers),
// so neither process needs more than 20,000 open files.
func TestWaitLoadCopies(t *testing.T) {
	t.Parallel()

	const waits, repos = 10000, 1000
	url := os.Getenv("MERGEPACE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("MERGEPACE_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("mp_load_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := neturl.Parse(url)
	u.Path = "/" + name
	db, err := store.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		admin.Close(context.Background())
	})
	warned := &countWarns{}
	a, srvA, starts := workHubServer(t)
	b, launchersURL, _ := launcherServer(t)
	b.Launch.Store = starts
	copies := []*Server{a, b}
	urls := []string{srvA.URL, strings.TrimSuffix(launchersURL, "/api/v1/launchers")}
	for _, s := range copies {
		s.Log = slog.New(warned)
		s.WaitLength = 10 * time.Second
		s.ShareWaits(db, true)
		connected := make(chan struct{}, 1)
		go store.ListenOffers(ctx, u.String(), s.OfferNotified, func() {
			s.OffersListening()
			select {
			case connected <- struct{}{}:
			default:
			}
		}, func(err error) { t.Log("listen:", err) })
		<-connected
	}
	t.Cleanup(func() { a.StopWaits(); b.StopWaits() })

	now := time.Now()
	job := loadJob{URLs: urls, Repos: repos}
	for i := range waits {
		tok, c, err := a.Tokens.MakeWorker([]string{fmt.Sprintf("acme/r%d", i%repos)}, "builder", "", 0, now)
		if err != nil {
			t.Fatal(err)
		}
		a.Issued.Add(c, now)
		b.Issued.Add(c, now)
		job.Tokens = append(job.Tokens, tok)
	}
	jobFile := t.TempDir() + "/job.json"
	raw, _ := json.Marshal(job)
	os.WriteFile(jobFile, raw, 0o600)
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "-test.run", "^TestWaitLoadCopiesWorkers$", "-test.v")
	cmd.Env = append(os.Environ(), "MERGEPACE_LOAD_JOB="+jobFile)
	stdin, _ := cmd.StdinPipe()
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	var ru0, ru1 syscall.Rusage
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	open := func() int {
		n := 0
		for _, s := range copies {
			s.hub.mu.Lock()
			n += len(s.hub.waiting)
			s.hub.mu.Unlock()
		}
		return n
	}
	peak := 0
	waitUntil(t, "every wait to be open", func() bool {
		peak = max(peak, open())
		return peak >= waits
	})
	connected := time.Since(start)
	var rows int
	if c, err := pgx.Connect(ctx, u.String()); err == nil {
		c.QueryRow(ctx, `SELECT count(*) FROM worker_waits WHERE until > now()`).Scan(&rows)
		c.Close(ctx)
	}
	// One start per repository, decided on the copy its workers don't wait on.
	decided := map[string]time.Time{}
	var starting sync.WaitGroup
	offersAt := time.Now()
	for r := range repos {
		repo := fmt.Sprintf("acme/r%d", r)
		id := fmt.Sprintf("s-%08x", r)
		starts.AddStart(ctx, launcher.Start{ID: id, Repo: repo, LauncherID: "w", Role: "builder", Reason: "load", At: now, Result: launcher.ResultPending})
		decided[id] = time.Now()
		starting.Add(1)
		go func() {
			defer starting.Done()
			sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			workerKind{copies[1-r%2]}.Start(sctx, launcher.Launcher{ID: "w", Tier: "standard"}, "",
				launcher.Request{Repo: repo, Role: "builder", StartID: id, Reason: "load", Tier: "standard"})
		}()
	}
	sent := func() int {
		n := 0
		starts.each("", "", func(s *launcher.Start) {
			if s.Offer == launcher.OfferSent {
				n++
			}
		})
		return n
	}
	waitUntil(t, "every start to be sent", func() bool { return sent() >= repos })
	offersTook := time.Since(offersAt)
	starting.Wait()
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
	runtime.ReadMemStats(&after)
	stdin.Close() // the workers stop and say what they saw
	cmd.Wait()
	var res loadResult
	for _, line := range strings.Split(out.String(), "\n") {
		if rest, ok := strings.CutPrefix(line, "RESULT "); ok {
			json.Unmarshal([]byte(rest), &res)
		}
	}
	var lat []time.Duration
	for id, at := range res.Acked {
		lat = append(lat, at.Sub(decided[id]))
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	pct := func(p float64) time.Duration {
		if len(lat) == 0 {
			return 0
		}
		return lat[min(len(lat)-1, int(p*float64(len(lat))))].Round(time.Millisecond)
	}
	cpu := time.Duration(ru1.Utime.Nano()+ru1.Stime.Nano()-ru0.Utime.Nano()-ru0.Stime.Nano()) * time.Nanosecond
	took := time.Since(start)
	t.Logf("2 copies, %d waits over %d repositories: peak %d open at once, %s after the workers began (%d wait rows in the database); "+
		"%d of %d starts, each decided on the other copy, confirmed in %s (start decided to confirmed: p50 %s, p99 %s, max %s); "+
		"%d waits answered (%.0f a second over %s), %d failed; %d warnings; servers' CPU %s, heap +%d MB",
		waits, repos, peak, connected.Round(time.Millisecond), rows, sent(), repos, offersTook.Round(time.Millisecond), pct(0.5), pct(0.99), pct(1),
		res.Answered, float64(res.Answered)/took.Seconds(), took.Round(time.Second), res.Failed, warned.n.Load(), cpu.Round(time.Millisecond),
		(int64(after.HeapAlloc)-int64(before.HeapAlloc))>>20)
	if peak != waits || sent() != repos || res.Failed > 0 {
		t.Errorf("peak %d (want %d), %d of %d starts confirmed, %d waits failed; worker output:\n%s", peak, waits, sent(), repos, res.Failed, tail(out.String(), 2000))
	}
}

type loadJob struct {
	URLs   []string `json:"urls"`
	Tokens []string `json:"tokens"`
	Repos  int      `json:"repos"`
}

type loadResult struct {
	Answered, Failed int64
	Acked            map[string]time.Time
}

// countWarns counts the servers' warnings (and drops them).
type countWarns struct{ n atomic.Int64 }

func (c *countWarns) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelWarn }
func (c *countWarns) Handle(context.Context, slog.Record) error    { c.n.Add(1); return nil }
func (c *countWarns) WithAttrs([]slog.Attr) slog.Handler           { return c }
func (c *countWarns) WithGroup(string) slog.Handler                { return c }

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// TestWaitLoadCopiesWorkers is TestWaitLoadCopies' workers, in their own
// process: each waits on its repository's copy, confirms what it gets on
// the same copy and waits again, until its standard input closes; then it
// prints what it saw.
func TestWaitLoadCopiesWorkers(t *testing.T) {
	t.Parallel()

	path := os.Getenv("MERGEPACE_LOAD_JOB")
	if path == "" {
		t.Skip("run by TestWaitLoadCopies")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var job loadJob
	json.Unmarshal(raw, &job)
	stop := make(chan struct{})
	go func() {
		io.Copy(io.Discard, os.Stdin)
		close(stop)
	}()
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: len(job.Tokens), MaxConnsPerHost: 0,
		DialContext: (&net.Dialer{Timeout: 30 * time.Second}).DialContext}, Timeout: time.Minute}
	var mu sync.Mutex
	res := loadResult{Acked: map[string]time.Time{}}
	var answered, failed atomic.Int64
	var wg sync.WaitGroup
	for i, tok := range job.Tokens {
		wg.Add(1)
		go func() {
			defer wg.Done()
			base := job.URLs[(i%job.Repos)%2]
			for {
				select {
				case <-stop:
					return
				default:
				}
				req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/work/wait", nil)
				req.Header.Set("Authorization", "Bearer "+tok)
				resp, err := client.Do(req)
				if err != nil || resp.StatusCode != http.StatusOK {
					select {
					case <-stop: // the servers are shutting down
					default:
						failed.Add(1)
						if resp != nil {
							t.Logf("wait: %d", resp.StatusCode)
						} else {
							t.Logf("wait: %v", err)
						}
					}
					if resp != nil {
						resp.Body.Close()
					}
					return
				}
				var out struct {
					Starts []offer `json:"starts"`
				}
				json.NewDecoder(resp.Body).Decode(&out)
				resp.Body.Close()
				answered.Add(1)
				for _, o := range out.Starts {
					body := strings.NewReader(`{"start_id":"` + o.StartID + `"}`)
					req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/work/ack", body)
					req.Header.Set("Authorization", "Bearer "+tok)
					if resp, err := client.Do(req); err == nil {
						if resp.StatusCode == http.StatusOK {
							mu.Lock()
							res.Acked[o.StartID] = time.Now()
							mu.Unlock()
						}
						resp.Body.Close()
					}
				}
			}
		}()
	}
	<-stop
	client.CloseIdleConnections()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select { // open waits end within the wait length
	case <-done:
	case <-time.After(time.Minute):
	}
	mu.Lock()
	res.Answered, res.Failed = answered.Load(), failed.Load()
	out, _ := json.Marshal(res)
	mu.Unlock()
	fmt.Println("RESULT " + string(out))
}
