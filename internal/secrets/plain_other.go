// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package secrets

// Outside Windows, the secrets in files are in plain text with mode 0600. On macOS that
// is only for InFolder. On Linux it is always so: servers have no keyring, and that of a
// desktop is locked until the person logs in, when the background job already runs.

func protect(b []byte) ([]byte, error)   { return b, nil }
func unprotect(b []byte) ([]byte, error) { return b, nil }
