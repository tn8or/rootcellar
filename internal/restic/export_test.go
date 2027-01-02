// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"testing"
	"time"
)

// StopAfter sets how long restic gets to stop, until the test ends.
func StopAfter(t *testing.T, d time.Duration) {
	old := waitDelay
	waitDelay = d
	t.Cleanup(func() { waitDelay = old })
}
