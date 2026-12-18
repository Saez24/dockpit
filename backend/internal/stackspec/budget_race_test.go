//go:build race

package stackspec

import "time"

// parseTimeBudget is generous under the race detector, which slows a 256 KiB
// parse by about a factor of ten, more on a loaded host.
const parseTimeBudget = 3 * time.Second
