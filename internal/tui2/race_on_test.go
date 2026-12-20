//go:build race

package tui2

// raceEnabled reports that the test binary runs under the race detector,
// which makes CPU-bound assertions several times slower.
const raceEnabled = true
