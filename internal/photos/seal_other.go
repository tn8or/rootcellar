// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package photos

import "os"

// seal makes the files unreadable. It is only used by tests, as there is no Photos library
// here.
func seal(paths []string) error {
	for _, path := range paths {
		if err := os.Chmod(path, 0); err != nil {
			return err
		}
	}
	return nil
}
