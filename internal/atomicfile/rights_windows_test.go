// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"testing"

	"golang.org/x/sys/windows"
)

// waysToLimit are the ways that a file can have got its rights.
var waysToLimit = map[string]func(path string) error{
	"own":           UserOnly,
	"of the folder": func(string) error { return nil },
	"both": func(path string) error {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			return err
		}
		old, _, err := sd.DACL()
		if err != nil {
			return err
		}
		guests, err := windows.CreateWellKnownSid(windows.WinBuiltinGuestsSid)
		if err != nil {
			return err
		}
		acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
			AccessPermissions: windows.GENERIC_READ, AccessMode: windows.GRANT_ACCESS,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(guests)},
		}}, old)
		if err != nil {
			return err
		}
		return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.UNPROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
	},
}

// rights asks for the owner and the group too. If only the access list is asked for, Windows
// tells them for a list that nobody has set, and not for others.
func rights(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, rightsInfo)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(sd)
	return sd.String()
}
