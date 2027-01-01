// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"slices"

	"golang.org/x/sys/windows"
)

// UserOnly gives the current user and SYSTEM, and nobody else, access to the
// file. The mode bits do not do that on Windows, and its ssh refuses a key that
// others can read.
func UserOnly(path string) error {
	return restrict(path, windows.WinLocalSystemSid)
}

// UserAndAdministrators gives the current user, SYSTEM and Administrators, and
// nobody else, access to the file.
func UserAndAdministrators(path string) error {
	return restrict(path, windows.WinLocalSystemSid, windows.WinBuiltinAdministratorsSid)
}

// restrict gives the current user and others, and nobody else, access to the file.
func restrict(path string, others ...windows.WELL_KNOWN_SID_TYPE) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sids := []*windows.SID{user.User.Sid}
	for _, other := range others {
		sid, err := windows.CreateWellKnownSid(other)
		if err != nil {
			return err
		}
		// The current user may be SYSTEM.
		if !slices.ContainsFunc(sids, sid.Equals) {
			sids = append(sids, sid)
		}
	}
	var entries []windows.EXPLICIT_ACCESS
	for _, sid := range sids {
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		})
	}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		return err
	}
	// A protected list inherits nothing from the folder.
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

// copyRights gives a file the access list of another one in the same folder. What the folder
// gives to both is not copied.
func copyRights(from, to string) error {
	sd, err := windows.GetNamedSecurityInfo(from, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	what := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		what |= windows.PROTECTED_DACL_SECURITY_INFORMATION
	} else {
		what |= windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	}
	return windows.SetNamedSecurityInfo(to, windows.SE_FILE_OBJECT, what, nil, nil, acl, nil)
}
