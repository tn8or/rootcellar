// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package datadir

// CheckTarget is for Windows, where the background job has more rights than the person whose
// files it backs up.
func CheckTarget(string) error { return nil }
