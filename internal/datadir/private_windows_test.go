// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/tn8or/rootcellar/internal/account"
	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// allow replaces the access list of path. It needs no special rights, as we own it.
func allow(t *testing.T, path, sddl string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

const trusted = "(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

func TestFolderWithFiles(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	me := "(A;OICI;FA;;;" + user.User.Sid.String() + ")"
	for name, tc := range map[string]struct {
		access  string
		refused bool
	}{
		"only trusted":             {"D:P" + trusted + me, false},
		"others read":              {"D:P" + trusted + me + "(A;OICI;0x1200a9;;;BU)", false},
		"new files are the makers": {"D:P" + trusted + me + "(A;OICIIO;FA;;;CO)", false},
		"others are kept out":      {"D:P(D;OICI;WD;;;BG)" + trusted + me, false},
		"everyone writes":          {"D:P" + trusted + me + "(A;OICI;FA;;;WD)", true},
		"as in ProgramData":        {"D:P" + trusted + me + "(A;OICI;0x1200a9;;;BU)(A;CI;0x116;;;BU)", true},
		"others change access":     {"D:P" + trusted + me + "(A;;WD;;;BU)", true},
		"others delete in it":      {"D:P" + trusted + me + "(A;;0x40;;;AU)", true},
		"others write below":       {"D:P" + trusted + me + "(A;OICIIO;FA;;;AU)", true},
		"no list at all":           {"D:NO_ACCESS_CONTROL", true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "config.yaml"))
			allow(t, dir, tc.access)
			err := Dir(dir).Create()
			if (err != nil) != tc.refused {
				t.Errorf("got %v, want refused %v", err, tc.refused)
			}
			if err != nil && (!strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "config.yaml")) {
				t.Errorf("the error does not say what to do: %v", err)
			}
		})
	}
}

func TestLooseFileInFolder(t *testing.T) {
	d := newDir(t)
	loose := filepath.Join(d.SSH(), "known_hosts")
	writeFile(t, loose)
	if err := d.Create(); err != nil {
		t.Fatal(err)
	}
	allow(t, loose, "D:P"+trusted+"(A;;FA;;;WD)")
	if err := d.Create(); err == nil || !strings.Contains(err.Error(), loose) {
		t.Errorf("got %v", err)
	}
}

// Everything that the program itself makes must pass at the next start.
func TestOwnFolderPassesAgain(t *testing.T) {
	d := newDir(t)
	writeFile(t, filepath.Join(d.Cache(), "a", "b"))
	for path, restrict := range map[string]func(string) error{
		d.Config(): atomicfile.UserAndAdministrators, d.State(): nil, filepath.Join(d.SSH(), "id_ed25519"): atomicfile.UserOnly,
	} {
		if err := atomicfile.Write(path, []byte("x"), restrict); err != nil {
			t.Fatal(err)
		}
	}
	lock, err := d.Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	for range 2 {
		if err := d.Create(); err != nil {
			t.Error(err)
		}
	}
}

// SYSTEM works in the folder of a person, who must not be able to send it elsewhere.
func TestLockKeepsTheFolderInPlace(t *testing.T) {
	d := newDir(t)
	link := filepath.Join(t.TempDir(), "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, string(d)).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	lock, err := Dir(link).Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	dir, err := lock.Dir()
	want, statErr := os.Stat(string(d))
	got, gotErr := os.Lstat(string(dir))
	if err != nil || statErr != nil || gotErr != nil || !os.SameFile(want, got) || strings.Contains(string(dir), "link") {
		t.Fatalf("the lock is in %s, %v, %v, %v, want %s", dir, err, statErr, gotErr, d)
	}
	for _, path := range []string{string(dir), filepath.Dir(string(dir))} {
		if err := os.Rename(path, path+" moved"); err == nil {
			t.Errorf("%s was moved", path)
		}
	}
	if err := os.Remove(filepath.Join(string(dir), lockName)); err == nil {
		t.Error("the lock was removed")
	}
}

func TestLockIsNotALink(t *testing.T) {
	d := newDir(t)
	other := filepath.Join(t.TempDir(), "other")
	writeFile(t, other)
	link := filepath.Join(string(d), lockName)
	if err := os.Symlink(other, link); err != nil {
		if account.IsAdministrator() {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	if lock, err := d.Lock("run"); err == nil || !strings.Contains(err.Error(), link) {
		if err == nil {
			lock.Unlock()
		}
		t.Errorf("got %v", err)
	}
	if err := os.Remove(other); err != nil { // the link now leads nowhere
		t.Fatal(err)
	}
	if lock, err := d.Lock("run"); err == nil {
		lock.Unlock()
		t.Error("locked a link that leads nowhere")
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("a file was made where the link leads: %v", err)
	}
}

func TestPerson(t *testing.T) {
	me, err := account.Current()
	if err != nil {
		t.Fatal(err)
	}
	d := newDir(t)
	if err := d.Create(); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Person(); err != nil || got != me {
		t.Errorf("got %+v, %v, want %+v", got, err, me)
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	if !account.IsAdministrator() {
		t.Skip("the rest needs an administrator")
	}
	// As a folder that was made in a window for an administrator.
	if err := windows.SetNamedSecurityInfo(string(d), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, administrators, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Person(); err != nil || got != me {
		t.Errorf("of Administrators: got %+v, %v, want %+v", got, err, me)
	}
	allow(t, string(d), "D:P"+trusted+"(A;OICI;0x1200a9;;;BU)")
	if got, err := d.Person(); err == nil {
		t.Errorf("nobody is in the list, but got %+v", got)
	}
}

func TestOnlyAdministrators(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if !account.IsAdministrator() {
		t.Skip("only an administrator can give a folder to Administrators")
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	const users = "(A;OICI;0x1200a9;;;BU)"
	mine := "(A;OICI;FA;;;" + user.User.Sid.String() + ")"
	for name, tc := range map[string]struct {
		folder, file string
		owner        *windows.SID // of the folder
		refused      bool
	}{
		"others read":             {trusted + users, trusted + users, administrators, false},
		"it belongs to a person":  {trusted + users, trusted + users, user.User.Sid, true},
		"a person changes it":     {trusted + mine, trusted, administrators, true},
		"a person changes a file": {trusted + users, trusted + mine, administrators, true},
	} {
		dir := t.TempDir()
		file := filepath.Join(dir, "rootcellar.exe")
		writeFile(t, file)
		for path, access := range map[string]string{dir: tc.folder, file: tc.file} {
			allow(t, path, "D:P"+access)
		}
		// The file belongs to the person who runs this, which is put right.
		for path, owner := range map[string]*windows.SID{dir: tc.owner, file: user.User.Sid} {
			if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := OnlyAdministrators(dir); (err != nil) != tc.refused {
			t.Errorf("%s: %v, want refused %v", name, err, tc.refused)
		}
	}
}

func TestTrusted(t *testing.T) {
	user, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	if err != nil {
		t.Fatal(err)
	}
	for sid, want := range map[string]bool{
		"S-1-5-21-1-2-3-1001": true, "S-1-5-18": true, "S-1-5-32-544": true,
		"S-1-5-21-1-2-3-1002": false, "S-1-5-32-545": false, "S-1-1-0": false,
	} {
		s, err := windows.StringToSid(sid)
		if err != nil {
			t.Fatal(err)
		}
		if got := isTrusted(s, user); got != want {
			t.Errorf("%s: %v, want %v", sid, got, want)
		}
	}
}

func TestDiskWithoutAccessLists(t *testing.T) {
	dir := t.TempDir()
	if err := checkDisk(dir); err != nil {
		t.Errorf("the disk with %s: %v", dir, err)
	}
	if err := checkDisk(filepath.Join(dir, "not there", "yet")); err != nil {
		t.Errorf("a new folder: %v", err)
	}
	if err := checkDiskFlags(dir, windows.FILE_CASE_PRESERVED_NAMES); err == nil || !strings.Contains(err.Error(), "another disk") {
		t.Errorf("a disk like exFAT: %v", err)
	}
}
