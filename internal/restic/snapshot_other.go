// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package restic

// CanSnapshot tells whether Repo.Snapshot can be set: restic can only use shadow copies on
// Windows, with the rights. Tests replace it.
var CanSnapshot = func() bool { return false }
