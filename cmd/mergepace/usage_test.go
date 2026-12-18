package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	mpusage "github.com/mergepace/mergepace/internal/usage"
)

func TestUsageCodexSendsTheSums(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/usage" || r.Header.Get("Authorization") != "Bearer mpt_k" {
			t.Errorf("call %s", r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	t.Setenv("MERGEPACE_URL", srv.URL)
	t.Setenv("MERGEPACE_TOKEN", "mpt_k")
	out := capture(t)
	oldIn := usageIn
	t.Cleanup(func() { usageIn = oldIn })
	usageIn = strings.NewReader(`{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":4,"output_tokens":3}}` + "\n")
	if code, err := runUsageCmd([]string{"codex", "--repo", "acme/app", "--start", "s-0000abcd"}); err != nil || code != 0 {
		t.Fatalf("%d %v", code, err)
	}
	if got["start_id"] != "s-0000abcd" || got["kind"] != "final" || got["source"] != "codex-exec" || got["tokens"].(map[string]any)["read"].(float64) != 6 {
		t.Fatalf("sent %v", got)
	}
	// An empty stream sends nothing and says so.
	got = nil
	usageIn = strings.NewReader("")
	out.Reset()
	if code, err := runUsageCmd([]string{"codex", "--repo", "acme/app"}); err != nil || code != 0 || got != nil || !strings.Contains(out.String(), "nothing was sent") {
		t.Fatalf("empty: %d %v %v %q", code, err, got, out.String())
	}
}

// The worker sends a final report per task (claude) and snapshots before
// renewing (codex); another command sends nothing.
func TestWorkReportsUsage(t *testing.T) {
	old := renewMin
	renewMin = 10 * time.Millisecond
	t.Cleanup(func() { renewMin = old })
	f := &fakeWork{auth: map[string]string{}, work: true,
		// A long lease: no renewal (so no snapshot) can fire before the quick run ends, even on a slow runner.
		next: `{"status":"assigned","task":{"ref":"#7","title":"t"},"lease":{"id":"L1","expires":"` + time.Now().Add(time.Hour).Format(time.RFC3339Nano) + `"}}`}
	srv := httptest.NewServer(f.handler(t))
	defer srv.Close()
	var mu sync.Mutex
	var sent []mpusage.Report
	snapshot := make(chan struct{})
	var once sync.Once
	record := func(_ context.Context, token string, r mpusage.Report) error {
		if token != "mpt_START" {
			t.Errorf("report sent with %q", token)
		}
		if r.Kind == "snapshot" {
			once.Do(func() { close(snapshot) })
		}
		mu.Lock()
		sent = append(sent, r)
		mu.Unlock()
		return nil
	}
	claude := `{"type":"result","is_error":false,"num_turns":3,"session_id":"s","usage":{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}` + "\n"
	w := newTestWorker(f, srv, "builder", func(_ context.Context, _, _ []string, _ string, out io.Writer) error {
		io.WriteString(out, claude)
		return nil
	})
	w.agent, w.report = "claude", record
	if err := w.pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].Kind != "final" || sent[0].Task != "#7" || sent[0].Role != "builder" || !strings.HasPrefix(sent[0].StartID, "s-") || *sent[0].Tokens.Read != 5 || sent[0].End != "done" {
		t.Fatalf("claude: %+v", sent)
	}

	sent = nil
	f.next = `{"status":"assigned","task":{"ref":"#8","title":"t"},"lease":{"id":"L2","expires":"` + time.Now().Add(30*time.Millisecond).Format(time.RFC3339Nano) + `"}}`
	w = newTestWorker(f, srv, "builder", func(_ context.Context, _, _ []string, _ string, out io.Writer) error {
		io.WriteString(out, `{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":0,"output_tokens":1}}`+"\n")
		// The agent runs until a renewal has sent the snapshot.
		select {
		case <-snapshot:
		case <-time.After(time.Minute): // a safety net, far longer than the test needs
		}
		return nil
	})
	w.agent, w.report = "codex", record
	if err := w.pass(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	kinds := []string{}
	for _, r := range sent {
		kinds = append(kinds, r.Kind)
	}
	mu.Unlock()
	if len(kinds) < 2 || kinds[0] != "snapshot" || kinds[len(kinds)-1] != "final" {
		t.Fatalf("codex reports: %v", kinds)
	}

	sent = nil
	w = newTestWorker(f, srv, "builder", func(_ context.Context, _, _ []string, _ string, out io.Writer) error {
		io.WriteString(out, claude)
		return nil
	})
	w.report = record // agent "./a": not a preset
	w.pass(context.Background())
	if len(sent) != 0 {
		t.Fatalf("another command sent %v", sent)
	}
}

// The claim's renewal keeps sending snapshots until the work returns, which
// is after the final report: a snapshot then sends nothing, so the final
// report is always the last one.
func TestNoSnapshotAfterFinal(t *testing.T) {
	col := mpusage.NewClaudeCollector()
	io.WriteString(col, `{"type":"result","is_error":false,"num_turns":1,"session_id":"s","usage":{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`+"\n")
	var kinds []string
	w := &workCmd{report: func(_ context.Context, _ string, r mpusage.Report) error {
		kinds = append(kinds, r.Kind)
		return nil
	}}
	w.cur = &runUsage{col: col, token: "mpt_START", base: mpusage.Report{Repo: "acme/app", StartID: "s-1"}}
	w.sendUsage(context.Background(), "snapshot", "")
	w.sendUsage(context.Background(), "final", "done")
	w.sendUsage(context.Background(), "snapshot", "")
	if len(kinds) != 2 || kinds[0] != "snapshot" || kinds[1] != "final" {
		t.Fatalf("reports: %v", kinds)
	}
}

// A final report the server refuses because of its task is sent once more
// without the task, so the start still ends.
func TestFinalReportRetriesWithoutRefusedTask(t *testing.T) {
	t.Parallel()
	col := mpusage.NewClaudeCollector()
	io.WriteString(col, `{"type":"result","is_error":false,"num_turns":1,"session_id":"s","usage":{"input_tokens":5,"output_tokens":2,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`+"\n")
	var tasks []string
	w := &workCmd{report: func(_ context.Context, _ string, r mpusage.Report) error {
		tasks = append(tasks, r.Task)
		if r.Task != "" {
			return fmt.Errorf("%w: \"task\" is refused", errUsageRefused)
		}
		return nil
	}}
	w.cur = &runUsage{col: col, token: "mpt_START", base: mpusage.Report{Repo: "acme/app", StartID: "s-1", Task: "odd task"}}
	w.sendUsage(context.Background(), "final", "done")
	if len(tasks) != 2 || tasks[0] != "odd task" || tasks[1] != "" {
		t.Fatalf("tasks sent: %q", tasks)
	}
}
