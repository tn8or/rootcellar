// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

// retry calls do again for a while if Windows refuses it, as it does not let a file be
// replaced at the moment when another program reads it, or the other way round.
func retry(do func() error) error {
	const pause, tries = 5 * time.Millisecond, 100
	for try := 1; ; try++ {
		err := do()
		refused := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !refused || try == tries {
			return err
		}
		time.Sleep(pause)
	}
}
