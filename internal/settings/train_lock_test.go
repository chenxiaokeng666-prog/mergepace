package settings

import (
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

// A repository's own merge train can't get past the server's lock: (#5914):
// with merge.train locked or "stricter" on off it stays off, and a locked
// merge.train_size is the server's.
func TestApplyKeepsTheTrainLock(t *testing.T) {
	t.Parallel()
	base := config.Default()
	base.Train = config.Train{Mode: config.TrainOff, Size: 3}
	st := Settings{Train: config.TrainAuto, TrainSize: 10}

	if got := st.Apply(base); !got.TrainOn() || got.Train.Size != 10 {
		t.Errorf("open: %+v, want the repository's own", got.Train)
	}
	for _, mode := range []string{config.LockLocked, config.LockStricter} {
		base.Lock.Modes = map[string]string{"merge.train": mode, "merge.train_size": config.LockLocked}
		if got := st.Apply(base); got.TrainOn() || got.Train.Size != 3 {
			t.Errorf("%s: %+v, want off and the server's size", mode, got.Train)
		}
	}
}
