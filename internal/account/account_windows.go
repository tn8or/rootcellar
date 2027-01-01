// SPDX-License-Identifier: MPL-2.0

package account

import (
	"fmt"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func current() (Person, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return Person{}, err
	}
	name, _, _, _ := user.User.Sid.LookupAccount("") // only for texts
	return Person{ID: user.User.Sid.String(), Name: name}, nil
}

// profiles has a key for each person who has logged in to this computer.
const profiles = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\`

// Lookup returns the person with this SID, if it is a person who has logged in here.
func Lookup(sid *windows.SID) (Person, error) {
	name, _, kind, err := sid.LookupAccount("")
	if err != nil {
		return Person{}, fmt.Errorf("find the account %s: %w", sid, err)
	}
	if kind != windows.SidTypeUser {
		return Person{}, fmt.Errorf("%s is not the account of a person", name)
	}
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, profiles+sid.String(), registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return Person{}, fmt.Errorf("find the home folder of %s: %w", name, err)
	}
	defer key.Close()
	home, _, err := key.GetStringValue("ProfileImagePath")
	if err == nil {
		home, err = registry.ExpandString(home)
	}
	if err != nil {
		return Person{}, fmt.Errorf("find the home folder of %s: %w", name, err)
	}
	return Person{ID: sid.String(), Name: name, Home: home}, nil
}

// IsAdministrator tells whether the program has the rights of an administrator. SYSTEM has
// them, but an administrator only when the program is started with "Run as administrator".
func IsAdministrator() bool {
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	// The token 0 is that of the one who runs this.
	member, err := windows.Token(0).IsMember(administrators)
	return err == nil && member
}
