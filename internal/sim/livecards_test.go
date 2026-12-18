package sim

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// hostCalls is every call Mergepace made to the code host so far.
func (h *Host) hostCalls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, in := range h.installs {
		n += in.calls
	}
	return n
}

// todayLoad is GET /r/{repo}/live, Today's cards, on copy c.
func todayLoad(t *testing.T, s *runState, c *serverCopy, repo string) string {
	t.Helper()
	resp, err := s.http.Get(c.api.URL + "/r/" + repo + "/live")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("Today's cards: %d\n%s", resp.StatusCode, b)
	}
	return string(b)
}

// loadingRow marks the answer given while no cards are kept yet.
const loadingRow = `hx-trigger="load delay:3s"`

// #4704: after a restart with two copies, the first Today load on a copy
// that just started answers from the cards saved before it, without a call
// to the code host.
func TestTodayAfterRestartAnswersFromSavedCards(t *testing.T) {
	t.Parallel()
	cfg := Defaults()
	cfg.Agents, cfg.Repos, cfg.Hours, cfg.Copies = 2, 1, 1, 2
	cfg.RestartAt = 30 * time.Minute
	var repo, saved string
	cfg.beforeRestart = func(s *runState) {
		repo = s.repos[0]
		if b := todayLoad(t, s, s.copies[0], repo); !strings.Contains(b, loadingRow) {
			t.Errorf("cards before any read:\n%s", b)
		}
		s.copies[0].app.WaitLiveReads()
		if saved = todayLoad(t, s, s.copies[0], repo); strings.Contains(saved, loadingRow) {
			t.Errorf("no cards after the read:\n%s", saved)
		}
	}
	ran := false
	cfg.afterRestart = func(s *runState) {
		ran = true
		s.waitReads()
		calls := s.host.hostCalls()
		b := todayLoad(t, s, s.copies[1], repo)
		if n := s.host.hostCalls() - calls; n != 0 {
			t.Errorf("the first Today load after the restart called the code host %d times, want none", n)
		}
		if strings.Contains(b, loadingRow) || !strings.Contains(b, `id="prs"`) {
			t.Errorf("the first Today load after the restart has no saved cards:\n%s", b)
		}
	}
	runScenario(t, cfg)
	if !ran {
		t.Fatal("the server didn't restart")
	}
}
