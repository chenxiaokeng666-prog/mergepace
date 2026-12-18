package setupcheck

import (
	"context"
	"testing"
	"time"
)

// questionSettings also gives a question label.
type questionSettings struct {
	fakeSettings
	label string
}

func (q questionSettings) QuestionLabel(string) string { return q.label }

// questionHost records the question label it was asked to read and
// answers that it is missing.
type questionHost struct {
	fakeHost
	asked string
}

func (h *questionHost) Read(ctx context.Context, repo string, f *Facts) error {
	h.asked = f.QuestionLabel
	if err := h.fakeHost.Read(ctx, repo, f); err != nil {
		return err
	}
	if f.QuestionLabel != "" {
		f.QuestionExists = No
	}
	return nil
}

// #2340: Settings that know the question label pass it to the code host,
// and the task label row keeps the answer; Settings that don't leave it
// unchecked.
func TestRunnerQuestionLabel(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name     string
		settings Settings
		want     string
		exists   Check
	}{
		{"known", questionSettings{label: " needs-answer "}, "needs-answer", No},
		{"not known", fakeSettings{}, "", NotRead},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := &questionHost{fakeHost: fakeHost{repos: []string{"acme/a"}}}
			r := &Runner{Host: h, Settings: c.settings, Now: func() time.Time { return runAt }}
			rows, err := r.Refresh(context.Background(), "acme/a")
			if err != nil {
				t.Fatal(err)
			}
			if h.asked != c.want {
				t.Errorf("asked for %q, want %q", h.asked, c.want)
			}
			for _, row := range rows {
				if row.Key == KeyTaskLabel && (row.Question != c.want || row.QuestionExists != c.exists) {
					t.Errorf("task label row: question %q %v", row.Question, row.QuestionExists)
				}
			}
		})
	}
}
