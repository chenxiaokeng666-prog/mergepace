package web

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/route"
)

// The connector's instructions keep reviewer sessions away from tasks: one
// claim stops that account's connector approvals counting (#3070).
func TestMCPInstructionsReviewersNeverTakeTasks(t *testing.T) {
	t.Parallel()
	s := &Server{Router: &route.Router{}}
	if got := s.mcpServer().Instructions; !strings.Contains(got, "Reviewer sessions never call next_task or claim_task.") {
		t.Errorf("instructions don't keep reviewers from tasks: %q", got)
	}
}
