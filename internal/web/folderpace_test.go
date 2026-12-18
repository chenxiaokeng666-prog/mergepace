package web

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/route"
)

func TestBusyFolderLines(t *testing.T) {
	t.Parallel()
	if busyFolderLines(nil) != nil || folderHeld(nil) != "" {
		t.Error("no queue: nothing to say")
	}
	q := &route.Queue{Folders: []route.FolderLoad{{Folder: "internal/web", Open: 2, Waiting: 6}, {Folder: "docs", Open: 2}}}
	got := busyFolderLines(q)
	if len(got) != 2 || got[0] != "internal/web: 2 open, 6 tasks wait" || got[1] != "docs: 2 open" {
		t.Errorf("lines %q", got)
	}
	// Held only when nothing can start and tasks wait for a folder.
	h := folderHeld(q)
	if !strings.Contains(h, "6 tasks wait for a busy folder, internal/web (2 open)") {
		t.Errorf("held %q", h)
	}
	q.Ready = 1
	if folderHeld(q) != "" {
		t.Error("a task can start: no hold to name")
	}
	q.Ready = 0
	q.Folders[0].Waiting = 0
	if folderHeld(q) != "" {
		t.Error("no task waits: no hold to name")
	}
}
