// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package secrets

// Outside Windows, the secrets in files are in plain text with mode 0600. On macOS that
// is only for InFolder. Other systems, such as Linux, are for development and tests.

func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
