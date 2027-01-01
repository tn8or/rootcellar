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

const rightsInfo = windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION

// copyRights gives a new file the access list of another one in the same folder, and its owner
// and group.
func copyRights(from, to string) error {
	old, err := windows.GetNamedSecurityInfo(from, windows.SE_FILE_OBJECT, rightsInfo)
	if err != nil {
		return err
	}
	now, err := windows.GetNamedSecurityInfo(to, windows.SE_FILE_OBJECT, rightsInfo)
	if err != nil {
		return err
	}
	// Mostly, both have only what the folder gives them. To set the same again would mark
	// the list as one that was set.
	if old.String() == now.String() {
		return nil
	}
	acl, _, err := old.DACL()
	if err != nil {
		return err
	}
	control, _, err := old.Control()
	if err != nil {
		return err
	}
	what := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if control&windows.SE_DACL_PROTECTED != 0 {
		what = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	// Only an administrator may give a file to somebody else. Without that, it belongs to
	// whoever has changed it, as with any editor. It is done first, while the file still has
	// the access list that lets its maker do so.
	owner, _, ownerErr := old.Owner()
	group, _, groupErr := old.Group()
	if ownerErr == nil && groupErr == nil {
		_ = windows.SetNamedSecurityInfo(to, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION, owner, group, nil, nil)
	}
	return windows.SetNamedSecurityInfo(to, windows.SE_FILE_OBJECT, what, nil, nil, acl, nil)
}
