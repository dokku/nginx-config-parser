//go:build !race

package nginxconfig

// raceEnabled is set when the tests run under the race detector, whose bookkeeping can add a few allocations to a run
const raceEnabled = false
