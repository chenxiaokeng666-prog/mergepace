package web

import (
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/setupcheck"
)

// With the alerts, synced and flaky marks full of one organization's
// repositories, another organization's marks are kept (no extra read for it).
func TestStatusIssueStateEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	var st statusIssueState
	now := time.Unix(1000, 0)
	st.putAlerts("Calm/Repo", repoAlerts{On: setupcheck.Yes})
	st.putSync("Calm/Repo", statusIssueSync{Number: 7})
	st.flakyRefused("calm/repo", now)
	for i := 0; i < statusIssueMax+10; i++ {
		r := fmt.Sprintf("busy/r%d", i)
		st.putAlerts(r, repoAlerts{})
		st.putSync(r, statusIssueSync{})
		st.flakyRefused(r, now)
	}
	if _, ok := st.getAlerts("calm/repo"); !ok {
		t.Error("the other organization's alerts were dropped")
	}
	if s, ok := st.getSync("CALM/repo"); !ok || s.Number != 7 {
		t.Errorf("the other organization's synced mark = %+v, %v", s, ok)
	}
	if st.flakyAllow("calm/repo", now.Add(time.Minute), false) {
		t.Error("the other organization's flaky refusal was dropped")
	}
	for name, n := range map[string]int{"alerts": st.alerts.Len(), "synced": st.synced.Len(), "flaky": st.flaky.Len()} {
		if n != statusIssueMax {
			t.Errorf("%s holds %d, want %d (oldest of the busy one evicted, not cleared)", name, n, statusIssueMax)
		}
	}
	st.forgetAlerts("Calm/repo")
	if _, ok := st.getAlerts("calm/repo"); ok {
		t.Error("forgetAlerts kept the entry")
	}
	st.keep([]string{fmt.Sprintf("busy/r%d", statusIssueMax+9)})
	if st.synced.Len() != 1 || st.alerts.Len() != 1 {
		t.Errorf("keep left %d synced", st.synced.Len())
	}
}
