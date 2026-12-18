package web

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// freshSite is approvedSite with the base branch moved since #42's base
// commit by two commits that change files.
func freshSite(t *testing.T, files ...string) (*Server, *prHost) {
	t.Helper()
	app, h := approvedSite(t, true)
	list := make([]string, len(files))
	for i, f := range files {
		list[i] = `{"filename":"` + f + `"}`
	}
	h.mu.Lock()
	h.compare = `{"status":"ahead","ahead_by":2,"commits":[{"sha":"aaaaaaaaaaaaaaaa1"},{"sha":"bbbbbbbbbbbbbbbb2"}],"files":[` + strings.Join(list, ",") + `]}`
	h.mu.Unlock()
	// The default branch's files: web and api hold code, docs and
	// docs/plain only docs, docs/guide a Go file that embeds its Markdown.
	app.pickerHost = &pickerFake{head: "m1", paths: []string{
		"go.mod", "README.md", "web/app.ts", "web/README.md", "api/server.go",
		"docs/notes.md", "docs/plain/a.md", "docs/plain/shot.png",
		"docs/guide/guide.go", "docs/guide/x.md", "docs/guide/deep/y.md",
	}}
	return app, h
}

// failingFresh is a FreshPassStore that can't be read or written; take,
// when set, is TakeFreshPass's error instead.
type failingFresh struct{ take error }

func (f failingFresh) TakeFreshPass(context.Context, string, store.FreshPass, time.Time, time.Time, []int, func(store.FreshPass) bool) (store.FreshPass, bool, error) {
	if f.take != nil {
		return store.FreshPass{}, false, f.take
	}
	return store.FreshPass{}, false, errors.New("database down")
}

func (failingFresh) NoteFreshHold(context.Context, string, store.FreshHold, time.Time, time.Time) (time.Time, error) {
	return time.Time{}, errors.New("database down")
}

func (failingFresh) FreshHold(context.Context, string, int) (store.FreshHold, bool, error) {
	return store.FreshHold{}, false, errors.New("database down")
}

// failingNext is a database whose "next to merge" slot can't be read.
type failingNext struct{ failingFresh }

func (failingNext) NextToMerge(context.Context, string) (store.NextToMerge, bool, error) {
	return store.NextToMerge{}, false, errors.New("database down")
}

func (failingNext) TakeNextToMerge(context.Context, string, func(store.NextToMerge, bool) (store.NextToMerge, bool)) (store.NextToMerge, bool, error) {
	return store.NextToMerge{}, false, errors.New("database down")
}
