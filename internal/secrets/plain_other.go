// SPDX-License-Identifier: MPL-2.0

//go:build !darwin && !windows

package secrets

// Rootcellar supports macOS and Windows only. Elsewhere, such as on Linux, the
// secrets are in plain text in files with mode 0600. That is for development and
// tests only.

func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
