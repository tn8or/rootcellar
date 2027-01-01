// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package atomicfile

import "os"

// UserOnly does nothing, as the mode 0600 already keeps others out.
func UserOnly(string) error { return nil }

// UserAndAdministrators does nothing, as the mode 0600 already keeps others out.
func UserAndAdministrators(string) error { return nil }

// copyRights gives a file the mode of another one.
func copyRights(from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return err
	}
	return os.Chmod(to, info.Mode().Perm())
}
