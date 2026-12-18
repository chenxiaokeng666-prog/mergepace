package route

import "context"

// PullFilesAt is the optional part of a Source that lists a pull
// request's files for its head commit, so a list the git host adapter
// already read for that head (for a merge decision) is used, not read
// again. pullFiles uses it when the head is known; a Source without it
// falls back to PullFiles.
type PullFilesAt interface {
	PullFilesAt(ctx context.Context, owner, name string, number int, head string) ([]string, error)
}
