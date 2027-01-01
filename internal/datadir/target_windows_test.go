// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/tn8or/rootcellar/internal/account"
)

// safeFolder makes a folder at the top of the disk with Windows that only administrators can
// change.
func safeFolder(t *testing.T) string {
	t.Helper()
	if !account.IsAdministrator() {
		t.Skip("needs an administrator")
	}
	dir, err := os.MkdirTemp(os.Getenv("SystemDrive")+`\`, "rootcellar test ")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	setOwner(t, dir, "S-1-5-32-544")
	allow(t, dir, "D:P"+trusted)
	return dir
}

func setOwner(t *testing.T, path, owner string) {
	t.Helper()
	sid, err := windows.StringToSid(owner)
	if err == nil {
		err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, sid, nil, nil, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func wantUnsafe(t *testing.T, path string, texts ...string) {
	t.Helper()
	err := CheckTarget(path)
	if !errors.Is(err, ErrUnsafeTarget) {
		t.Errorf("%s: got %v", path, err)
		return
	}
	for _, text := range append(texts, path, "SFTP", "rootcellar run") {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("%s: %v does not say %q", path, err, text)
		}
	}
}

func TestTargetOfAPerson(t *testing.T) {
	wantUnsafe(t, t.TempDir())
	wantUnsafe(t, filepath.Join(t.TempDir(), "not there"))
	wantUnsafe(t, `\\.\C:\backup`)
}

func TestTargetOfAdministrators(t *testing.T) {
	const everyone = "(A;OICI;FA;;;WD)"
	want := func(path string) {
		t.Helper()
		if err := CheckTarget(path); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	dir := safeFolder(t)
	target := filepath.Join(dir, "backup")
	if err := CheckTarget(target); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrUnsafeTarget) {
		t.Errorf("nothing there: got %v", err)
	}
	pack := filepath.Join(target, "data", "ab")
	locks := filepath.Join(target, "locks")
	for _, folder := range []string{pack, locks} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := OnlyAdministrators(target); err != nil {
		t.Fatal(err)
	}
	want(target)
	wantUnsafe(t, `\\?\`+target)

	// Everybody can change a folder in it, however deep.
	for _, folder := range []string{pack, locks, target} {
		allow(t, folder, "D:P"+trusted+everyone)
		wantUnsafe(t, target, folder)
		allow(t, folder, "D:P"+trusted)
	}
	want(target)
	me, err := account.Current()
	if err != nil {
		t.Fatal(err)
	}
	setOwner(t, locks, me.ID) // who could change the list
	wantUnsafe(t, target, locks)
	setOwner(t, locks, "S-1-5-32-544")

	// Everybody can move the folder that it is in.
	for _, right := range []string{"(A;;SD;;;WD)", "(A;;0x40;;;WD)", "(A;;WD;;;WD)"} { // 0x40 is to delete what is in it
		allow(t, dir, "D:P"+trusted+right)
		wantUnsafe(t, target, dir)
	}
	// To add to it, or to change what is made in it later, does no harm.
	allow(t, dir, "D:P"+trusted+"(A;;LCRP;;;WD)(A;OICIIO;FA;;;WD)")
	allow(t, target, "D:P"+trusted)
	want(target)
	allow(t, dir, "D:P"+trusted)

	// A link, also one that an administrator has made.
	if err := os.Remove(locks); err != nil {
		t.Fatal(err)
	}
	link(t, t.TempDir(), locks)
	wantUnsafe(t, target, locks, "is a link")
	if err := os.Remove(locks); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "link")
	link(t, target, other)
	wantUnsafe(t, other, "is a link")
	wantUnsafe(t, filepath.Join(other, "data"), "is a link")
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
}

// restic opens a path as it is written, but Windows drops dots and spaces at the end of a name
// for most programs. So another folder than the one that restic uses would be looked at.
func TestTargetIsWhatResticOpens(t *testing.T) {
	wantUnsafe(t, `\\?\C:\Program Files.\Rootcellar`)
	wantUnsafe(t, `C:\Program Files \Rootcellar`)

	safe := safeFolder(t)
	if err := os.Mkdir(filepath.Join(safe, "backup"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := OnlyAdministrators(safe); err != nil {
		t.Fatal(err)
	}
	if err := CheckTarget(filepath.Join(safe, "backup")); err != nil {
		t.Fatal(err)
	}
	for _, end := range []string{".", " ", "..", ". "} {
		// Everybody can change this one, which is next to it.
		real := `\\?\` + safe + end
		if err := os.MkdirAll(real+`\backup`, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(real) })
		wantUnsafe(t, real+`\backup`)
		wantUnsafe(t, safe+end+`\backup`)
	}
}

func TestTargetPath(t *testing.T) {
	for path, want := range map[string]string{
		`C:\backup`: `C:\backup`, `C:/a/./b//c/../backup/`: `C:\a\b\backup`, `c:\Backup.old\.hidden`: `c:\Backup.old\.hidden`,
		`C:\PROGRA~1\x`: `C:\PROGRA~1\x`, `C:\`: `C:\`, `//server/share/a b`: `\\server\share\a b`, `C:\a.\..\b`: `C:\b`,
	} {
		if got, err := TargetPath(path); err != nil || got != want {
			t.Errorf("%s is %s, %v, want %s", path, got, err, want)
		}
	}
	for _, path := range []string{
		`\\?\C:\backup`, `//?/C:/backup`, `\\?\UNC\server\share`, `\\.\C:\backup`, `\??\C:\backup`, `\\?\GLOBALROOT\Device\x`,
		`C:\a.\b`, `C:\a \b`, `C:\a...\b`, `C:\b.`, `C:\b `, `C:/a./b`, `\\server\share.\b`, `\\server\share\a \b`, `\\server.\share\b`,
		`C:\a:b\c`, `C:\a::$INDEX_ALLOCATION\b`, `C:\a\NUL`, `C:\con\b`, `C:\a\com1`, `C:backup`, `backup`, `\backup`,
	} {
		if got, err := TargetPath(path); !errors.Is(err, ErrUnsafeTarget) {
			t.Errorf("%s is %s, %v", path, got, err)
		}
	}
}

// Another way to write a folder gets the same answer, as it is the same folder.
func TestTargetWrittenInOtherWays(t *testing.T) {
	safe := safeFolder(t)
	target := filepath.Join(safe, "a long name for the backups")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := OnlyAdministrators(safe); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.GetShortPathName(name, &b[0], uint32(len(b))); err != nil {
		t.Fatal(err)
	}
	short := windows.UTF16ToString(b)
	t.Logf("the short name is %s", short)
	ways := []string{short, strings.ToUpper(target), filepath.ToSlash(target), target + `\..\` + filepath.Base(target)}
	for _, way := range ways {
		if err := CheckTarget(way); err != nil {
			t.Errorf("%s: %v", way, err)
		}
	}
	allow(t, target, "D:P"+trusted+"(A;OICI;FA;;;WD)")
	for _, way := range ways {
		if err := CheckTarget(way); !errors.Is(err, ErrUnsafeTarget) {
			t.Errorf("everybody can change it, but %s: got %v", way, err)
		}
	}
}

func TestTargetOnAShareOfThisComputer(t *testing.T) {
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	const here = "on this computer"
	for _, server := range []string{"localhost", "127.0.0.1", "127.1.2.3", "--1.ipv6-literal.net", name, strings.ToLower(name), "LOCALHOST@8080"} {
		wantUnsafe(t, `\\`+server+`\C$\backup`, here)
	}
	wantUnsafe(t, `\\localhost\C$`, here)
	if isThisComputer("192.0.2.1") {
		t.Error("another computer is this one")
	}

	// Windows tells it too, also when the name does not.
	f, err := os.Open(`\\` + name + `\C$\Windows`)
	if err != nil {
		t.Skipf("the share of the disk cannot be opened: %v", err)
	}
	defer f.Close()
	if loopback, smb, err := remoteProtocol(f); !loopback || !smb || err != nil {
		t.Errorf("loopback %v, SMB %v, %v", loopback, smb, err)
	}
}

func TestTargetOnADriveThatIsNotThere(t *testing.T) {
	for letter := 'Z'; letter > 'C'; letter-- {
		drive := string(letter) + `:\`
		if _, err := os.Stat(drive); err == nil {
			continue
		}
		if err := CheckTarget(drive + "backup"); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrUnsafeTarget) {
			t.Errorf("%s: got %v", drive, err)
		}
		return
	}
}

// The service only uses the folder of the person whose setup was approved.
func TestApprovedFolderOfAnother(t *testing.T) {
	if !account.IsAdministrator() {
		t.Skip("needs an administrator")
	}
	d := newDir(t)
	a := approve(t, d)
	const another = "S-1-5-21-1-2-3-1001"
	refused := func(what string, a Approval) {
		t.Helper()
		if root, err := a.Open(); !errors.Is(err, errNotApproved) {
			if err == nil {
				root.Close()
			}
			t.Errorf("%s: got %v", what, err)
		}
	}
	refused("the setup of another", Approval{Folder: a.Folder, Person: another})
	refused("nobody is known, but somebody can change it", Approval{Folder: a.Folder})
	mine := "(A;OICI;FA;;;" + a.Person + ")"
	allow(t, string(d), "D:P"+trusted+mine+"(A;OICI;FA;;;BU)")
	refused("everybody can change it", a)

	// One that belongs to Administrators, as when it is made in their window.
	setOwner(t, string(d), "S-1-5-32-544")
	allow(t, string(d), "D:P"+trusted+mine)
	if root, err := a.Open(); err != nil {
		t.Error(err)
	} else {
		root.Close()
	}
	allow(t, string(d), "D:P"+trusted+"(A;OICI;0x1200a9;;;"+a.Person+")")
	refused("its list names another", Approval{Folder: a.Folder, Person: another})
}
