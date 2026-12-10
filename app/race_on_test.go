//go:build race

package app

import "time"

// startDoesNotBlockBound is how long
// TestRunWithConfig_StartDoesNotBlock waits for RunWithConfig to
// return. The race detector slows node start-up several times over, so
// the bound is wider under -race.
const startDoesNotBlockBound = 120 * time.Second
