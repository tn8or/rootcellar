// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package sshconf

// restrict does nothing, as the mode 0600 already keeps others out.
func restrict(string) error { return nil }
