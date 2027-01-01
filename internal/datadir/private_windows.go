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
				return fmt.Errorf("%w. So its files may not be what they were. If somebody else made it, it is that person's setup. Leave it, and use --data-dir with a folder of your own. "+
					"Otherwise, if Rootcellar runs in the background, let an administrator run \"rootcellar uninstall\" first. Then rename the folder, and run \"rootcellar setup\" to get a new one that is safe. "+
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

// securityOf returns who owns path, and who has access to it.
func securityOf(path string) (*windows.SECURITY_DESCRIPTOR, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, &os.PathError{Op: "read the access list of", Path: path, Err: err}
	}
	return sd, nil
}

func checkOwner(path string, user *windows.SID) error {
	sd, err := securityOf(path)
	if err != nil {
		return err
	}
	return checkOwnerIn(sd, path, user)
}

func checkOwnerIn(sd *windows.SECURITY_DESCRIPTOR, path string, user *windows.SID) error {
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
	sd, err := securityOf(path)
	if err != nil {
		return err
	}
	return checkAccessIn(sd, path, user)
}

func checkAccessIn(sd *windows.SECURITY_DESCRIPTOR, path string, user *windows.SID) error {
	if err := checkOwnerIn(sd, path, user); err != nil {
		return err
	}
	// An entry that is only for new files in a folder counts too.
	return checkRights(sd, path, writeRights, true, func(sid *windows.SID) bool { return isTrusted(sid, user) })
}

// checkRights refuses path if somebody who is not trusted has one of rights. below also
// counts the entries that are only for what is made in a folder.
func checkRights(sd *windows.SECURITY_DESCRIPTOR, path string, rights windows.ACCESS_MASK, below bool, trusted func(*windows.SID) bool) error {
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
		if !below && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		switch ace.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
			continue
		case windows.ACCESS_ALLOWED_ACE_TYPE:
		default:
			return loose // a rare kind, which may allow anything
		}
		if ace.Mask&rights == 0 {
			continue
		}
		// The entries for creators and owners are about people who are checked here
		// as well.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !trusted(sid) && !sid.IsWellKnown(windows.WinCreatorOwnerSid) && !sid.IsWellKnown(windows.WinCreatorOwnerRightsSid) {
			return loose
		}
	}
	return nil
}

// checkOwned refuses the open folder f of an approved setup if it now belongs to somebody
// else, or if others than the person who made it, administrators and SYSTEM can change it.
func checkOwned(f *os.File, a Approval) error {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return &os.PathError{Op: "read the access list of", Path: a.Folder, Err: err}
	}
	person, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid) // when nobody else is known
	if a.Person != "" {
		person, err = windows.StringToSid(a.Person)
	}
	if err != nil {
		return err
	}
	if err := checkAccessIn(sd, a.Folder, person); err != nil {
		return err
	}
	// It may belong to Administrators, and then the list tells whose it is.
	people, err := peopleIn(sd, a.Folder)
	if err != nil {
		return err
	}
	if a.Person != "" && len(people) == 1 && !people[0].Equals(person) {
		return fmt.Errorf("%s is now the setup of another person", a.Folder)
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
	sd, err := securityOf(path)
	if err != nil {
		return nil, err
	}
	return peopleIn(sd, path)
}

func peopleIn(sd *windows.SECURITY_DESCRIPTOR, path string) ([]*windows.SID, error) {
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

func lockFile(f *os.File) error { return lockBytes(f, windows.LOCKFILE_EXCLUSIVE_LOCK) }

// probeLock gives errLocked if lockFile has locked the file. Two of these at a time do not
// see each other.
func probeLock(f *os.File) error { return lockBytes(f, 0) }

func lockBytes(f *os.File, how uint32) error {
	// Others cannot read the bytes that are locked, so these are far behind the text.
	at := &windows.Overlapped{OffsetHigh: 1}
	err := windows.LockFileEx(windows.Handle(f.Fd()), how|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, at)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return errLocked
	}
	return err
}
