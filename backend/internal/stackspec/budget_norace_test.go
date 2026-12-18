//go:build !race

package stackspec

import "time"

// parseTimeBudget bounds one parse in a normal build, as CI runs it (make
// test): tens of milliseconds are usual, the margin covers a loaded host. A
// parser that goes quadratic needs seconds.
const parseTimeBudget = 500 * time.Millisecond
