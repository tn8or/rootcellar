// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package account

func current() (Person, error) { return Person{}, nil }

// IsAdministrator is only for Windows.
func IsAdministrator() bool { return false }
