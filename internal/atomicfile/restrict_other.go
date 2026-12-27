// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package atomicfile

// UserOnly does nothing, as the mode 0600 already keeps others out.
func UserOnly(string) error { return nil }

// UserAndAdministrators does nothing, as the mode 0600 already keeps others out.
func UserAndAdministrators(string) error { return nil }
