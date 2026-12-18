package settings

import (
	"testing"

	"github.com/mergepace/mergepace/internal/config"
)

func TestTrainLooser(t *testing.T) {
	t.Parallel()
	on, off := config.Default(), config.Default()
	off.Train.Mode = config.TrainOff
	if got := TrainLooser(off, on); len(got) != 1 {
		t.Errorf("off to on: %v, want one line", got)
	}
	for name, c := range map[string][2]config.Config{"on to off": {on, off}, "no change": {on, on}, "off to off": {off, off}} {
		if got := TrainLooser(c[0], c[1]); got != nil {
			t.Errorf("%s: %v, want none", name, got)
		}
	}
	bigger := on
	bigger.Train.Size = 12
	if got := TrainLooser(on, bigger); got != nil {
		t.Errorf("a bigger train: %v, want none", got)
	}
}
