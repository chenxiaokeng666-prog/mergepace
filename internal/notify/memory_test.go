package notify_test

import (
	"testing"

	"github.com/mergepace/mergepace/internal/notify"
	"github.com/mergepace/mergepace/internal/notify/notifytest"
)

func TestMemory(t *testing.T) {
	notifytest.Run(t, func(*testing.T) notify.Store { return notify.NewMemory() })
}
