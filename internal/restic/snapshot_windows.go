// SPDX-License-Identifier: MPL-2.0

package restic

import "golang.org/x/sys/windows"

// CanSnapshot tells whether Repo.Snapshot can be set: Windows only lets SYSTEM and
// administrators make shadow copies. Tests replace it.
var CanSnapshot = func() bool {
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	// The token 0 is that of the one who runs this. SYSTEM is a member, but an
	// administrator is not before the program is started with "Run as administrator".
	member, err := windows.Token(0).IsMember(administrators)
	return err == nil && member
}
