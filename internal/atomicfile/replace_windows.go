// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// Windows does not let os.Rename replace a file that another program reads with os.ReadFile.
// An os.Root opens files in the way that allows it, and replaces them so too. What remains
// is a file that some other program has open, such as one against viruses, or an older
// Rootcellar. That is over soon, so it is tried again.

func replace(from, to string) error {
	return retry(func() error {
		root, err := os.OpenRoot(filepath.Dir(to))
		if err != nil {
			return err
		}
		defer root.Close()
		return root.Rename(filepath.Base(from), filepath.Base(to))
	})
}

func read(path string) (data []byte, err error) {
	err = retry(func() error {
		root, err := os.OpenRoot(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer root.Close()
		f, err := root.Open(filepath.Base(path))
		if err != nil {
			return err
		}
		defer f.Close()
		data, err = io.ReadAll(f)
		return err
	})
	return data, err
}

// retried is called with the number of the try that ended it. Tests replace it.
var retried = func(int) {}

const pause, tries = 5 * time.Millisecond, 100

func retry(do func() error) error {
	for try := 1; ; try++ {
		err := do()
		refused := errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !refused || try == tries {
			retried(try)
			return err
		}
		time.Sleep(pause)
	}
}
