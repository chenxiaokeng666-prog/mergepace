package route

import (
	"strconv"
	"testing"
)

// A full planner-questions cache gives up the busiest organization's oldest
// read, never another organization's (#3508).
func TestPlannerQuestionsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	q := &Questions{}
	q.mu.Lock()
	defer q.mu.Unlock()
	c := q.cache()
	for i := 0; i < maxQuestionRepos-1; i++ {
		c.Put("questions\x00Big/r"+strconv.Itoa(i), questionsRead{label: "q"})
	}
	c.Put("questions\x00acme/app", questionsRead{label: "q"})
	c.Put("questions\x00big/new", questionsRead{label: "q"})
	if _, ok := c.Get("questions\x00acme/app"); !ok {
		t.Fatal("another organization's questions were dropped")
	}
	if _, ok := c.Get("questions\x00Big/r0"); ok {
		t.Fatal("the busiest organization's oldest read was kept")
	}
	if _, ok := c.Get("questions\x00big/new"); !ok {
		t.Fatal("the new read was not kept")
	}
	if c.Len() != maxQuestionRepos {
		t.Fatalf("len = %d, want %d", c.Len(), maxQuestionRepos)
	}
}
