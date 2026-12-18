//go:build !race

package mergerule

// raceOn is true when the tests run with -race, which makes them several
// times slower: the long random tests then try fewer cases.
const raceOn = false
