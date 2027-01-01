// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TargetPath returns path as both CheckTarget and restic must get it, so that they open the
// same. restic opens a path as it is written, but for most programs Windows drops dots and
// spaces at the end of a name, and takes some names for devices. Such a path is refused, as is
// one that says itself that it is not to be changed. What is left is only read in one way.
func TargetPath(path string) (string, error) {
	path = filepath.Clean(path)
	for _, prefix := range []string{`\\?`, `\\.`, `\??`} {
		if strings.HasPrefix(path, prefix) {
			return "", unsafeTarget{path, "it begins with " + prefix + `, which hides what it leads to. Write it without that`}
		}
	}
	if !filepath.IsAbs(path) {
		return "", unsafeTarget{path, "that is not a folder on a drive or a share"}
	}
	rest := path
	if len(path) > 1 && path[1] == ':' {
		rest = path[2:]
	}
	for name := range strings.SplitSeq(rest, `\`) {
		switch {
		case name == "": // before the first, or after the drive
		case strings.HasSuffix(name, "."), strings.HasSuffix(name, " "):
			return "", unsafeTarget{path, fmt.Sprintf("%q ends with a dot or a space, which Windows can take for another folder", name)}
		case strings.Contains(name, ":"):
			return "", unsafeTarget{path, fmt.Sprintf("%q has a colon", name)}
		case !filepath.IsLocal(name):
			return "", unsafeTarget{path, fmt.Sprintf("%q is not the name of a folder in Windows", name)}
		}
	}
	return path, nil
}

// CheckTarget refuses a folder for the backups, or a share, where a person could make SYSTEM
// delete or move files elsewhere. restic works with paths there and follows links, so
// nobody but administrators may be able to put one in its way, now or later. A disk that
// has no links, such as one with exFAT, may stay. The error is fs.ErrNotExist if there is
// nothing at path, and ErrUnsafeTarget if it is refused.
func CheckTarget(path string) error {
	path, err := TargetPath(path)
	if err != nil {
		return err
	}
	drive := filepath.VolumeName(path)
	if strings.HasPrefix(drive, `\\`) {
		return checkSharedTarget(path, drive)
	}
	return checkLocalTarget(path, drive)
}

func checkLocalTarget(path, drive string) error {
	refuse := func(why string) error { return unsafeTarget{path, why} }
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return err
	}
	device := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.QueryDosDevice(name, &device[0], uint32(len(device))); err != nil {
		return missingTarget{path, err}
	}
	if strings.HasPrefix(windows.UTF16ToString(device), `\??\`) { // made by subst
		return refuse(drive + " is another name for a folder")
	}
	root, err := windows.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return err
	}
	switch windows.GetDriveType(root) {
	case windows.DRIVE_REMOTE:
		return refuse(drive + " is a network drive")
	case windows.DRIVE_NO_ROOT_DIR, windows.DRIVE_UNKNOWN:
		return missingTarget{path, windows.ERROR_PATH_NOT_FOUND}
	}
	var flags uint32
	if err := windows.GetVolumeInformation(root, nil, 0, nil, nil, &flags, nil, 0); err != nil {
		return missingTarget{path, err}
	}
	if flags&windows.FILE_SUPPORTS_REPARSE_POINTS == 0 {
		return nil
	}

	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	// From the top, so that nobody can change what has been looked at.
	place := drive + `\`
	names := strings.Split(strings.TrimPrefix(path, place), `\`)
	for n, name := range names {
		if name == "" { // the target is the whole drive
			break
		}
		if why, err := canMove(place, n == 0); err != nil {
			return missingTarget{path, err}
		} else if why {
			return refuse("others than administrators can move folders in " + place)
		}
		place = filepath.Join(place, name)
		if err := notALink(place); errors.Is(err, errLink) {
			return refuse(place + " is a link")
		} else if err != nil {
			return missingTarget{path, err}
		}
	}
	return checkRepository(path, system)
}

// moveRights on a folder let somebody put another one in its place, or in that of a folder
// in it.
const moveRights = windows.DELETE | fileDeleteChild | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL

// canMove tells whether others than administrators can move folder or what is in it. To make
// new folders in it does no harm.
func canMove(folder string, root bool) (bool, error) {
	sd, err := securityOf(folder)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	rights := windows.ACCESS_MASK(moveRights)
	if root { // which nobody can move
		rights &^= windows.DELETE
	}
	return !isSystem(owner) || checkRights(sd, folder, rights, false, isSystem) != nil, nil
}

// trustedInstaller owns the folders that come with Windows.
const trustedInstaller = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

func isSystem(sid *windows.SID) bool {
	return sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) || sid.String() == trustedInstaller
}

var errLink = errors.New("it is a link")

func notALink(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attributes, err := windows.GetFileAttributes(name)
	if err != nil {
		return err
	}
	if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errLink
	}
	return nil
}

// checkRepository refuses a folder with backups if others than administrators can change it
// or a folder in it. restic has none deeper than those in data.
func checkRepository(path string, system *windows.SID) error {
	folders := []string{path}
	for n := 0; n < len(folders); n++ {
		folder := folders[n]
		if err := checkAccess(folder, system); errors.Is(err, fs.ErrNotExist) && n > 0 {
			continue // restic has removed it
		} else if err != nil {
			return unsafeTarget{path, "others than administrators can change it: " + err.Error()}
		}
		if folder != path && !strings.EqualFold(folder, filepath.Join(path, "data")) {
			continue
		}
		entries, err := os.ReadDir(folder)
		if err != nil {
			return missingTarget{path, err}
		}
		for _, e := range entries {
			place := filepath.Join(folder, e.Name())
			if err := notALink(place); errors.Is(err, errLink) {
				return unsafeTarget{path, place + " is a link"}
			}
			if e.IsDir() {
				folders = append(folders, place)
			}
		}
	}
	return nil
}

func checkSharedTarget(path, share string) error {
	server, _, _ := strings.Cut(strings.TrimPrefix(share, `\\`), `\`)
	const here = "that share is on this computer"
	if isThisComputer(server) {
		return unsafeTarget{path, here}
	}
	f, err := os.Open(path)
	if err != nil {
		return missingTarget{path, err}
	}
	defer f.Close()
	real, err := realPath(f)
	if err != nil {
		return missingTarget{path, err}
	}
	if !strings.HasPrefix(real, `\\`) {
		return unsafeTarget{path, "it leads to " + real + " on this computer"}
	}
	loopback, smb, err := remoteProtocol(f)
	switch {
	case err != nil:
		return unsafeTarget{path, "Windows does not tell which computer that share is on: " + err.Error()}
	case loopback:
		return unsafeTarget{path, here}
	case !smb: // its server may be a program on this computer, and Windows does not tell
		return unsafeTarget{path, "that is not an ordinary share of Windows, so it cannot be seen which computer it is on"}
	}
	return nil
}

// remoteProtocol tells how Windows reaches a file on a share: whether the server is this
// computer, and whether it is with SMB, as usual.
func remoteProtocol(f *os.File) (loopback, smb bool, err error) {
	var info struct { // FILE_REMOTE_PROTOCOL_INFO
		_                              [0]uint64 // Windows refuses one that is not aligned like this
		version, size                  uint16
		protocol                       uint32
		major, minor, revision, unused uint16
		flags                          uint32
		generic                        [8]uint32
		specific                       [16]uint32
	}
	err = windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), windows.FileRemoteProtocolInfo, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	const isLoopback, isSMB = 1, 0x20000
	return info.flags&isLoopback != 0, info.protocol == isSMB, err
}

// isThisComputer tells whether server, as in the name of a share, is this computer.
func isThisComputer(server string) bool {
	server, _, _ = strings.Cut(server, "@") // a port follows
	server = strings.TrimSuffix(strings.ToLower(server), ".")
	if server == "" || server == "localhost" {
		return true
	}
	for _, kind := range []uint32{windows.ComputerNameNetBIOS, windows.ComputerNamePhysicalNetBIOS, windows.ComputerNameDnsHostname,
		windows.ComputerNamePhysicalDnsHostname, windows.ComputerNameDnsFullyQualified, windows.ComputerNamePhysicalDnsFullyQualified} {
		name := make([]uint16, 1024)
		size := uint32(len(name))
		if windows.GetComputerNameEx(kind, &name[0], &size) == nil && strings.EqualFold(server, windows.UTF16ToString(name)) {
			return true
		}
	}
	if v6, ok := strings.CutSuffix(server, ".ipv6-literal.net"); ok {
		v6, _, _ = strings.Cut(v6, "s") // a zone follows
		server = strings.ReplaceAll(v6, "-", ":")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addresses, _ := net.DefaultResolver.LookupIPAddr(ctx, server) // also takes an address
	ours, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(addresses, func(a net.IPAddr) bool {
		return a.IP.IsLoopback() || a.IP.IsUnspecified() || slices.ContainsFunc(ours, func(our net.Addr) bool {
			n, ok := our.(*net.IPNet)
			return ok && n.IP.Equal(a.IP)
		})
	})
}
