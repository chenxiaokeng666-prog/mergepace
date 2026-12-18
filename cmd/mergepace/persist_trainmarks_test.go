package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/web"
)

// The wired server keeps merge train marks in the database, with the merge
// holds (#6452); before the database is up every call fails, so no pull
// request joins a train.
func TestTrainMarksWiredToTheDatabase(t *testing.T) {
	t.Parallel()

	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	useDatabase(app, &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now})
	ms, ok := app.MergeHolds.(web.TrainMarkStore)
	if !ok {
		t.Fatal("MergeHolds doesn't keep train marks")
	}
	ctx := context.Background()
	save := func(store.TrainMark, bool) (store.TrainMark, store.TrainMarkEdit) {
		return store.TrainMark{Head: "abc"}, store.TrainMarkSave
	}
	if _, _, err := ms.EditTrainMark(ctx, "acme/app", 1, time.Now(), save); !errors.Is(err, errNoDB) {
		t.Fatalf("edit before the database is up: %v, want errNoDB", err)
	}
	if _, _, err := ms.TrainMarkOf(ctx, "acme/app", 1); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
	if _, err := ms.ReadyTrainMarks(ctx, "acme/app", time.Now()); !errors.Is(err, errNoDB) {
		t.Fatalf("ready before the database is up: %v, want errNoDB", err)
	}
	if err := ms.DropTrainMarks(ctx, "acme/app", []int{1}); !errors.Is(err, errNoDB) {
		t.Fatalf("drop before the database is up: %v, want errNoDB", err)
	}
}

// A pull request marked ready through one copy is ready for another one
// started later (#6452).
func TestTrainMarksSurviveRestart(t *testing.T) {
	url := freshDB(t)
	p, _, app := newPersister(t, url)
	useDatabase(app, p)
	p.conn.Store(p.db)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	ms := app.MergeHolds.(web.TrainMarkStore)
	if _, _, err := ms.EditTrainMark(ctx, "acme/app", 7, now, func(store.TrainMark, bool) (store.TrainMark, store.TrainMarkEdit) {
		return store.TrainMark{Head: "abc", Held: "Waiting: main moved", Ready: now}, store.TrainMarkSave
	}); err != nil {
		t.Fatal(err)
	}
	p2, _, app2 := newPersister(t, url)
	useDatabase(app2, p2)
	p2.conn.Store(p2.db)
	got, err := app2.MergeHolds.(web.TrainMarkStore).ReadyTrainMarks(ctx, "acme/app", now.Add(-time.Minute))
	if err != nil || len(got) != 1 || got[0].PR != 7 || got[0].Head != "abc" || !got[0].Ready.Equal(now) {
		t.Fatalf("after a restart: %+v %v", got, err)
	}
}
