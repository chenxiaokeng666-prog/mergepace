//go:build !unix

package sim

import "time"

// cpuTime isn't measured on this system: the report says 0.
func cpuTime() time.Duration { return 0 }
