package web

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
)

// The server file's lock: on merge.train and merge.train_size becomes the
// server level's lock, so no level below turns the train on or changes the
// size (#5914).
func TestServerLockHoldsTheTrain(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	cfg.Train = config.Train{Mode: config.TrainOff, Size: 3}
	cfg.Lock.Modes = map[string]string{"merge.train": config.LockStricter, "merge.train_size": config.LockLocked}
	server := serverLevelOf(cfg)
	if e := server.Settings[levels.Train]; e.Lock != levels.Stricter || e.Value != config.TrainOff {
		t.Fatalf("server's train %+v, want off, only stricter", e)
	}
	if e := server.Settings[levels.TrainSize]; e.Lock != levels.Locked || e.Value != 3 {
		t.Fatalf("server's train size %+v, want 3, locked", e)
	}
	org := &levels.Level{Ref: levelsOrg, Settings: map[levels.Setting]levels.Entry{
		levels.Train: {Value: config.TrainAuto}, levels.TrainSize: {Value: 10},
	}}
	eff, err := levels.Resolve(levels.Chain{Org: org, Repo: &levels.Level{Ref: levelsRepo}}, server)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := effectiveConfig(cfg, eff)
	if err != nil {
		t.Fatal(err)
	}
	if out.TrainOn() || out.Train.Size != 3 {
		t.Errorf("an organization under the server's lock: %+v, want off and 3", out.Train)
	}
	chain := store.StoredChain{Repo: &store.StoredLevel{Level: levels.Level{Ref: levelsRepo}}}
	if err := heldAllowed(chain, server, []store.Change{{Setting: levels.Train, Op: store.SetValue, Value: config.TrainAuto}}); err == nil {
		t.Error("turning the train on under the server's stricter off: want refused")
	}
	if err := heldAllowed(chain, server, []store.Change{{Setting: levels.TrainSize, Op: store.SetValue, Value: 10}}); err == nil {
		t.Error("changing a locked size: want refused")
	}
}

// ci.trusted_statuses set on an organization reaches its repositories'
// settings in force; under the server's "stricter" lock a level can only
// keep fewer of the server's pairs, never add one (#5914).
func TestTrustedStatusesFromLevels(t *testing.T) {
	t.Parallel()
	ci := config.TrustedStatus{Name: "ci", By: "octo-ci"}
	deploy := config.TrustedStatus{Name: "deploy", By: "deployer"}
	cfg := config.Default()
	server := serverLevelOf(cfg)
	if e := server.Settings[levels.TrustedStatuses]; !reflect.DeepEqual(e.Value, []config.TrustedStatus{}) || e.Lock != "" {
		t.Fatalf("server's list %+v, want none, open", e)
	}
	inForce := func(srv levels.Level, c levels.Chain) []config.TrustedStatus {
		t.Helper()
		eff, err := levels.Resolve(c, srv)
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := effectiveConfig(cfg, eff)
		if err != nil {
			t.Fatal(err)
		}
		return out.CI.TrustedStatuses
	}
	repo := &levels.Level{Ref: levelsRepo}
	if got := inForce(server, levels.Chain{Repo: repo}); len(got) != 0 {
		t.Errorf("nothing set: %+v, want none", got)
	}
	org := &levels.Level{Ref: levelsOrg, Settings: map[levels.Setting]levels.Entry{
		levels.TrustedStatuses: {Value: []config.TrustedStatus{ci, deploy}},
	}}
	if got := inForce(server, levels.Chain{Org: org, Repo: repo}); !reflect.DeepEqual(got, []config.TrustedStatus{ci, deploy}) {
		t.Errorf("organization's list: %+v", got)
	}

	locked := cfg
	locked.CI.TrustedStatuses = []config.TrustedStatus{ci}
	locked.Lock.Modes = map[string]string{"ci.trusted_statuses": config.LockStricter}
	strict := serverLevelOf(locked)
	if e := strict.Settings[levels.TrustedStatuses]; e.Lock != levels.Stricter {
		t.Fatalf("server's lock %+v, want only stricter", e)
	}
	if got := inForce(strict, levels.Chain{Org: org, Repo: repo}); !reflect.DeepEqual(got, []config.TrustedStatus{ci}) {
		t.Errorf("under the server's stricter lock: %+v, want only the server's pair", got)
	}
	chain := store.StoredChain{Repo: &store.StoredLevel{Level: levels.Level{Ref: levelsRepo}}}
	err := heldAllowed(chain, strict, []store.Change{{Setting: levels.TrustedStatuses, Op: store.SetValue, Value: []config.TrustedStatus{ci, deploy}}})
	if err == nil || !strings.Contains(err.Error(), "stricter") {
		t.Errorf("adding a pair under the server's stricter lock: %v, want refused", err)
	}
	if err := heldAllowed(chain, strict, []store.Change{{Setting: levels.TrustedStatuses, Op: store.SetValue, Value: []config.TrustedStatus{}}}); err != nil {
		t.Errorf("trusting none under it: %v", err)
	}
}
