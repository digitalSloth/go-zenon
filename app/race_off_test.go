//go:build !race

package app

import "time"

// startDoesNotBlockBound is how long
// TestRunWithConfig_StartDoesNotBlock waits for RunWithConfig to
// return. Without -race, start-up takes a few seconds.
const startDoesNotBlockBound = 30 * time.Second
