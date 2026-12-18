package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/levels"
)

// The server's file sets suggestions.apply at the server level, auto by
// default, and lock.suggestions.apply locks it there: an ask in the file is
// never lost for the default auto.
func TestSuggestionsApplyServerLevel(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	if e := serverLevelOf(cfg).Settings[levels.SuggestionsApply]; e.Value != config.SuggestionsAuto || e.Lock != "" {
		t.Fatalf("default: %+v, want auto, open", e)
	}
	cfg.Suggestions.Apply = config.SuggestionsAsk
	if e := serverLevelOf(cfg).Settings[levels.SuggestionsApply]; e.Value != config.SuggestionsAsk {
		t.Fatalf("file says ask: %+v", e)
	}
	cfg.Suggestions.Apply = "sometimes"
	if e := serverLevelOf(cfg).Settings[levels.SuggestionsApply]; e.Value != config.SuggestionsAsk {
		t.Fatalf("unreadable: %+v, want ask", e)
	}
	cfg.Lock.Modes = map[string]string{"suggestions.apply": config.LockLocked}
	if e := serverLevelOf(cfg).Settings[levels.SuggestionsApply]; e.Lock != levels.Locked {
		t.Fatalf("lock: %+v, want locked", e)
	}
}
