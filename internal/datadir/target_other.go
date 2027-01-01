// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package datadir

import "path/filepath"

// TargetPath returns path as restic is to get it.
func TargetPath(path string) (string, error) { return filepath.Clean(path), nil }

// CheckTarget is for Windows, where the background job has more rights than the person whose
// files it backs up.
func CheckTarget(string) error { return nil }
