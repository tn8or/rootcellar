// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package restic

// fetchCloudFiles is for macOS, where a program decides for itself and those it starts.
func fetchCloudFiles(bool) (undo func(), err error) { return func() {}, nil }
