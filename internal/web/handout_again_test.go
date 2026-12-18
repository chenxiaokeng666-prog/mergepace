package web

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
)

// #6458: a person's own connector session with write access hands a
// set-aside task out again, as Today's button does; a run Mergepace started,
// a reader, and a task that isn't set aside are refused.
func TestMCPHandOutAgain(t *testing.T) {
	t.Parallel()
	call := func(app *Server, args map[string]any) (any, error) {
		ctx := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
		raw, _ := json.Marshal(args)
		return app.mcpHandOutAgain(ctx, raw)
	}
	refused := func(err error, want string) bool {
		var ue *mcp.UserError
		return errors.As(err, &ue) && strings.Contains(ue.Msg, want)
	}

	_, app, _, book := roundsSite(t, "write")
	if _, err := call(app, map[string]any{"repo": "acme/app", "task": "#50", "agent": "octo/builder-s-00000000a1"}); !refused(err, "runs Mergepace started can't") {
		t.Fatalf("from a run Mergepace started: %v", err)
	}
	if _, err := call(app, map[string]any{"repo": "acme/app", "task": "#52"}); !refused(err, "isn't set aside") {
		t.Fatalf("not set aside: %v", err)
	}
	if _, err := call(app, map[string]any{"repo": "acme/app"}); !refused(err, "Say which task") {
		t.Fatalf("no task: %v", err)
	}
	if book.rounds("#50") != 3 {
		t.Fatal("a refused call reset the count")
	}
	out, err := call(app, map[string]any{"repo": "acme/app", "task": "#50"})
	if err != nil {
		t.Fatalf("hand it out again: %v", err)
	}
	if m, _ := out.(map[string]any); m["status"] != "handed_out" {
		t.Fatalf("answer %+v", out)
	}
	if book.rounds("#50") != 0 || book.resetBy["#50"] != "octo" {
		t.Fatalf("after: %d rounds, reset by %q", book.rounds("#50"), book.resetBy["#50"])
	}
	res, err := app.Router.Next(context.Background(), "acme/app", "octo/b2")
	if err != nil || res.Task == nil || res.Task.Ref != "#50" {
		t.Fatalf("next_task after: %+v %v, want #50", res, err)
	}

	_, reader, _, book2 := roundsSite(t, "read")
	if _, err := call(reader, map[string]any{"repo": "acme/app", "task": "#50"}); err == nil {
		t.Fatal("a reader handed a task out again")
	}
	if book2.rounds("#50") != 3 {
		t.Fatal("a reader reset the count")
	}
}
