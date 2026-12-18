package route

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

// The GitHub client is one adapter for each.
var (
	_ RepoFiles         = (*github.Client)(nil)
	_ StatusIssueWriter = github.IssueWriter{}
)

func TestWriteRefusal(t *testing.T) {
	for _, c := range []struct {
		err  error
		want error
	}{
		{nil, nil},
		{errors.New("timeout"), nil},
		{&github.Error{Status: http.StatusForbidden, Path: "/repos/o/r/issues"}, ErrNotAllowed},
		{fmt.Errorf("wrapped: %w", &github.Error{Status: http.StatusForbidden}), ErrNotAllowed},
		{&github.Error{Status: http.StatusGone, Path: "/repos/o/r/issues/3"}, ErrIssuesOff},
		{&github.Error{Status: http.StatusGone, Path: "/repos/o/r/contents/x"}, nil},
		{&github.Error{Status: http.StatusBadGateway}, nil},
		{ErrIssuesOff, ErrIssuesOff},
	} {
		if got := WriteRefusal(c.err); got != c.want {
			t.Errorf("WriteRefusal(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}
