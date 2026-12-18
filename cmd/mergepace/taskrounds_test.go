package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// Without the database every call fails, so no builder is started for
// requested changes, nothing is handed out and nothing is handed out again
// (fail closed, #316).
func TestTaskRoundsWithoutDatabase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	none := taskRoundsDB{conn: func() *store.DB { return nil }}
	if _, err := none.TaskRounds(ctx, "acme/app", []string{"#4"}); !errors.Is(err, errNoDB) {
		t.Fatalf("rounds: %v", err)
	}
	if _, err := none.TasksSetAside(ctx, "acme/app", 3, 10); !errors.Is(err, errNoDB) {
		t.Fatalf("set aside: %v", err)
	}
	if err := none.RecordTaskRounds(ctx, "acme/app", []store.TaskRound{{Task: "#4", ReviewID: "r", At: time.Now()}}); !errors.Is(err, errNoDB) {
		t.Fatalf("record: %v", err)
	}
	if err := none.ResetTaskRounds(ctx, "acme/app", "#4", "octo", time.Now()); !errors.Is(err, errNoDB) {
		t.Fatalf("reset: %v", err)
	}
	if err := none.MarkTaskRoundsLabelled(ctx, "acme/app", "#4", time.Now()); !errors.Is(err, errNoDB) {
		t.Fatalf("label mark: %v", err)
	}
}
