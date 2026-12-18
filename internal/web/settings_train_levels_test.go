package web

import (
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
)

// merge.train and merge.train_size set on an organization or a project reach
// the repository's settings in force, and a lock above keeps the repository
// from turning the train on (#5892).
func TestTrainFromLevels(t *testing.T) {
	t.Parallel()
	cfg := config.Default()
	server := serverLevelOf(cfg)
	if e := server.Settings[levels.Train]; e.Value != config.TrainAuto {
		t.Errorf("server's train %v, want auto", e.Value)
	}
	if e := server.Settings[levels.TrainSize]; e.Value != config.DefaultTrainSize {
		t.Errorf("server's train size %v, want %d", e.Value, config.DefaultTrainSize)
	}
	off := cfg
	off.Train.Mode = config.TrainOff
	if e := serverLevelOf(off).Settings[levels.Train]; e.Value != config.TrainOff {
		t.Errorf("server file's off: %v", e.Value)
	}

	inForce := func(c levels.Chain) config.Config {
		t.Helper()
		eff, err := levels.Resolve(c, server)
		if err != nil {
			t.Fatal(err)
		}
		out, _, err := effectiveConfig(cfg, eff)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	repo := &levels.Level{Ref: levelsRepo}
	if c := inForce(levels.Chain{Repo: repo}); !c.TrainOn() || c.TrainSize() != config.DefaultTrainSize {
		t.Errorf("nothing set: on %v size %d, want the server's", c.TrainOn(), c.TrainSize())
	}
	org := &levels.Level{Ref: levelsOrg, Settings: map[levels.Setting]levels.Entry{
		levels.Train: {Value: config.TrainOff}, levels.TrainSize: {Value: 3},
	}}
	if c := inForce(levels.Chain{Org: org, Repo: repo}); c.TrainOn() || c.Train.Size != 3 {
		t.Errorf("organization's off and 3: %+v", c.Train)
	}
	own := &levels.Level{Ref: levelsRepo, Settings: map[levels.Setting]levels.Entry{levels.Train: {Value: config.TrainAuto}}}
	if c := inForce(levels.Chain{Org: org, Repo: own}); !c.TrainOn() || c.TrainSize() != 3 {
		t.Errorf("repository's own auto under an open organization: %+v", c.Train)
	}
	org.Settings[levels.Train] = levels.Entry{Value: config.TrainOff, Lock: levels.Stricter}
	if c := inForce(levels.Chain{Org: org, Repo: own}); c.TrainOn() {
		t.Errorf("under a stricter off: %+v, want off", c.Train)
	}

	// Saving the repository's own auto under that lock is refused.
	chain := store.StoredChain{Org: &store.StoredLevel{Level: *org}, Repo: &store.StoredLevel{Level: levels.Level{Ref: levelsRepo}}}
	err := heldAllowed(chain, server, []store.Change{{Setting: levels.Train, Op: store.SetValue, Value: config.TrainAuto}})
	if err == nil || !strings.Contains(err.Error(), "stricter") {
		t.Errorf("turning it on under a stricter off: %v, want refused", err)
	}
	if err := heldAllowed(chain, server, []store.Change{{Setting: levels.Train, Op: store.SetValue, Value: config.TrainOff}}); err != nil {
		t.Errorf("keeping it off: %v", err)
	}
}
