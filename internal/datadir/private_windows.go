// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/tn8or/rootcellar/internal/account"
)

// descriptor gives the current user, SYSTEM and Administrators, and nobody else, all
// access to a folder and what is made in it.
func descriptor() (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return windows.SecurityDescriptorFromString(
		"D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
}

func makePrivate(path string) error {
	if err := checkDisk(path); err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sd, err := descriptor()
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

// checkDisk refuses a disk without access lists, such as one with exFAT, where
// everyone can read and change everything.
func checkDisk(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	root := make([]uint16, windows.MAX_LONG_PATH)
	if err := windows.GetVolumePathName(name, &root[0], uint32(len(root))); err != nil {
		return &os.PathError{Op: "find the disk of", Path: path, Err: err}
	}
	var flags uint32
	if err := windows.GetVolumeInformation(&root[0], nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return &os.PathError{Op: "read about the disk of", Path: path, Err: err}
	}
	return checkDiskFlags(path, flags)
}

func checkDiskFlags(path string, flags uint32) error {
	if flags&windows.FILE_PERSISTENT_ACLS == 0 {
		return fmt.Errorf("the disk with %s cannot protect files from other users, as it has no access lists (it may use exFAT or FAT32). The data folder must be on another disk, such as the one with Windows", path)
	}
	return nil
}

// checkPrivate limits an empty folder. In one with files, it looks at each of them, as
// every user can make folders and files in ProgramData.
func checkPrivate(path string, empty bool) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !empty {
		return filepath.WalkDir(path, func(name string, _ fs.DirEntry, err error) error {
			if err == nil {
				err = checkAccess(name, user.User.Sid)
			}
			switch {
			case err == nil, name != path && errors.Is(err, fs.ErrNotExist): // a running copy may have removed it
				return nil
			case name == path:
				return fmt.Errorf("%w. So its files may not be what they were. Rename the folder, and run \"rootcellar setup\" to get a new one that is safe. "+
					"If you had made a config.yaml, open the old and the new one in a text editor and copy the text over. "+
					"If the old folder was already in use, run \"rootcellar setup --join\" with your recovery code after that", err)
			}
			return fmt.Errorf("%w. If you do not know it, delete it. Otherwise make a new file with the same text, and delete the old one", err)
		})
	}
	// An owner can always change who has access.
	if err := checkOwner(path, user.User.Sid); err != nil {
		return fmt.Errorf("%w. Delete it, as it is empty, and try again", err)
	}
	want, err := descriptor()
	if err != nil {
		return err
	}
	dacl, _, err := want.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// isTrusted tells whether sid is the user, SYSTEM or Administrators.
func isTrusted(sid, user *windows.SID) bool {
	return sid.Equals(user) || sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

func checkOwner(path string, user *windows.SID) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return &os.PathError{Op: "read the owner of", Path: path, Err: err}
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return &os.PathError{Op: "read the owner of", Path: path, Err: err}
	}
	if !isTrusted(owner, user) {
		return fmt.Errorf("%s belongs to another user", path)
	}
	return nil
}

// writeRights are those that let somebody change a file or folder, what is in it, or
// who has access.
const writeRights = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | windows.FILE_WRITE_ATTRIBUTES |
	fileDeleteChild | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_WRITE | windows.GENERIC_ALL

const fileDeleteChild = 0x40

// checkAccess refuses a file or folder that has another owner, or that others than
// those we trust can change.
func checkAccess(path string, user *windows.SID) error {
	if err := checkOwner(path, user); err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return &os.PathError{Op: "read the access list of", Path: path, Err: err}
	}
	loose := fmt.Errorf("other users can change %s", path)
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && dacl == nil {
		return loose // without a list, everyone may do everything
	} else if err != nil {
		return &os.PathError{Op: "read the access list of", Path: path, Err: err}
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return &os.PathError{Op: "read the access list of", Path: path, Err: err}
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default:
			return loose // a rare kind, which may allow anything
		}
		if ace.Mask&writeRights == 0 {
			continue
		}
		// The entries for creators and owners are about people who are checked here
		// as well. One that is only for new files in a folder counts too.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !isTrusted(sid, user) && !sid.IsWellKnown(windows.WinCreatorOwnerSid) && !sid.IsWellKnown(windows.WinCreatorOwnerRightsSid) {
			return loose
		}
	}
	return nil
}

// OnlyAdministrators refuses a folder if others than administrators and SYSTEM can change
// it or anything in it. What an administrator has made in it may belong to that person, who
// could then change it also without the rights, so it is given to Administrators.
func OnlyAdministrators(path string) error {
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return err
	}
	// The folder comes first. If only they can change it, nobody else has made what is in it.
	return filepath.WalkDir(path, func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name != path && checkOwner(name, system) != nil {
			if err := windows.SetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, administrators, nil, nil, nil); err != nil {
				return &os.PathError{Op: "change the owner of", Path: name, Err: err}
			}
		}
		return checkAccess(name, system)
	})
}

// Person returns the person who made the data folder. It may belong to Administrators, as
// what is made in a window for an administrator does, so then it is the only person in its
// access list.
func (d Dir) Person() (account.Person, error) {
	me, err := account.Current()
	if err != nil {
		return account.Person{}, err
	}
	sids, err := peopleOf(string(d))
	if err != nil {
		return account.Person{}, err
	}
	if len(sids) != 1 {
		return account.Person{}, fmt.Errorf("it is not known who made the folder %s", d)
	}
	if sids[0].String() == me.ID {
		return me, nil
	}
	return account.Lookup(sids[0])
}

// peopleOf returns the owner of path if that is a person, and otherwise all the people
// in its access list.
func peopleOf(path string) ([]*windows.SID, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, &os.PathError{Op: "read the access list of", Path: path, Err: err}
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return nil, &os.PathError{Op: "read the owner of", Path: path, Err: err}
	}
	if isPerson(owner) {
		return []*windows.SID{owner}, nil
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		return nil, err
	}
	var people []*windows.SID
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return nil, &os.PathError{Op: "read the access list of", Path: path, Err: err}
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if isPerson(sid) && !slices.ContainsFunc(people, sid.Equals) {
			people = append(people, sid)
		}
	}
	return people, nil
}

func isPerson(sid *windows.SID) bool {
	_, _, kind, err := sid.LookupAccount("")
	return err == nil && kind == windows.SidTypeUser && !sid.IsWellKnown(windows.WinLocalSystemSid)
}

// realPath returns the path of an open file without links.
func realPath(f *os.File) (string, error) {
	for size := uint32(windows.MAX_PATH); ; {
		b := make([]uint16, size)
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &b[0], size, 0)
		if err != nil {
			return "", &os.PathError{Op: "find", Path: f.Name(), Err: err}
		}
		if n >= size {
			size = n + 1
			continue
		}
		path := windows.UTF16ToString(b)
		if share, ok := strings.CutPrefix(path, `\\?\UNC\`); ok {
			return `\\` + share, nil
		}
		return strings.TrimPrefix(path, `\\?\`), nil
	}
}

func lockFile(f *os.File) error {
	// Others cannot read the bytes that are locked, so these are far behind the text.
	at := &windows.Overlapped{OffsetHigh: 1}
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, at)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errLocked
	}
	return err
}
