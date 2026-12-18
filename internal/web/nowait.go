package web

import "time"

// noWait, set as a page wait in a test (rulesWait, labelsWait, looserWait),
// means the wait is over before it starts: the page answers with what is
// kept at once and the slow read runs on behind it. It stands for a slow
// code host or database without a real timer, so no test waits on the clock.
const noWait time.Duration = -1
