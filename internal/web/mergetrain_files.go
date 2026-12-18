package web

import (
	"context"
	"strconv"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/mergequeue"
)

const (
	// trainFilesMax is how many pull requests' changed files a copy keeps
	// for trains, trainFilesPerRepo how many of them one repository may
	// hold: bounded, so many repositories never grow it.
	trainFilesMax     = 2000
	trainFilesPerRepo = 200
	// trainFilesKept is the longest list kept for one pull request; a
	// longer one is read again next time (it names the whole train anyway
	// until then).
	trainFilesKept = keptFactsFiles
)

// trainFilesKey is "repo#pr@head": a pull request's changed files only
// change with its head, so the key never goes stale.
func trainFilesKey(repo string, pr int, head string) string {
	return repo + "#" + strconv.Itoa(pr) + "@" + head
}

// trainFillFiles sets each ready pull request's Files to the paths it
// changes, so a pull request the train leaves for a conflict is told which
// one pull request it clashes with (mergequeue.Train.Build). The paths of
// a pull request at one head are read once and kept (trainState.files), so
// each build reads only the pull requests with a new head. A list that
// can't be read, or that the host cut short (TooMany), stays empty and is
// read again next build: the start text then names the whole train.
func (s *Server) trainFillFiles(ctx context.Context, h codehost.Host, repo, repoID string, ready []mergequeue.Ready) {
	st := s.train()
	for i := range ready {
		key := ""
		if ready[i].Head != "" {
			key = trainFilesKey(repo, ready[i].Number, ready[i].Head)
			if paths, ok := st.files.Get(key); ok {
				ready[i].Files = paths
				continue
			}
		}
		f, err := h.ChangeFiles(ctx, repoID, ready[i].Number)
		if err != nil || f.TooMany {
			continue
		}
		ready[i].Files = f.Paths
		if key != "" && len(f.Paths) <= trainFilesKept {
			st.files.Put(key, f.Paths)
		}
	}
}
