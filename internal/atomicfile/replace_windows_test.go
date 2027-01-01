// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"sync/atomic"
	"testing"
)

// logTries logs at the end of the test how close it came to giving up on a file.
func logTries(t *testing.T) {
	var calls, again, most atomic.Int64
	was := retried
	retried = func(try int) {
		calls.Add(1)
		if try > 1 {
			again.Add(1)
		}
		for old := most.Load(); int64(try) > old && !most.CompareAndSwap(old, int64(try)); old = most.Load() {
		}
	}
	t.Cleanup(func() {
		retried = was
		t.Logf("%d of %d had to try again, and the most was %d of %d tries", again.Load(), calls.Load(), most.Load(), tries)
	})
}
