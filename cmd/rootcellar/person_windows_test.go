// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/tn8or/rootcellar/internal/command"
	"github.com/tn8or/rootcellar/internal/datadir"
)

var (
	netapi                 = windows.NewLazySystemDLL("netapi32.dll")
	netUserAdd             = netapi.NewProc("NetUserAdd")
	netUserDel             = netapi.NewProc("NetUserDel")
	netGroupAdd            = netapi.NewProc("NetLocalGroupAddMembers")
	createProcessWithLogon = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateProcessWithLogonW")
	deleteProfile          = windows.NewLazySystemDLL("userenv.dll").NewProc("DeleteProfileW")
)

// person is somebody with an account on this computer, who is not an administrator.
type person struct {
	t        *testing.T
	name     string
	password string // must never be shown
	sid      *windows.SID
	folder   string // where the commands run, with rootcellar.exe
	tests    string // this program, where the person can read it
	home     string
}

func utf16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		panic(err)
	}
	return p
}

// newPerson makes an account that is removed after the test, and a folder where that person
// has downloaded program.
func newPerson(t *testing.T, program string) *person {
	t.Helper()
	p := &person{t: t, name: "rootcellar-" + strings.ToLower(rand.Text()[:6]), password: rand.Text() + "-a1"}

	// USER_INFO_1
	info := struct {
		name, password *uint16
		age, privilege uint32
		home, comment  *uint16
		flags          uint32
		script         *uint16
	}{name: utf16(p.name), password: utf16(p.password), privilege: 1 /* USER_PRIV_USER */, flags: 1 /* UF_SCRIPT */ | 0x200 /* UF_NORMAL_ACCOUNT */}
	if code, _, _ := netUserAdd.Call(0, 1, uintptr(unsafe.Pointer(&info)), 0); code != 0 {
		t.Fatalf("no account was made: %v", windows.Errno(code))
	}
	t.Cleanup(p.remove)
	sid, _, _, err := windows.LookupSID("", p.name)
	if err != nil {
		t.Fatal(err)
	}
	p.sid = sid
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	group, _, _, err := users.LookupAccount("") // it has another name in other languages
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := netGroupAdd.Call(0, uintptr(unsafe.Pointer(utf16(group))), 0, uintptr(unsafe.Pointer(&sid)), 1); code != 0 && windows.Errno(code) != windows.ERROR_MEMBER_IN_ALIAS {
		t.Fatalf("the account is not one of the users: %v", windows.Errno(code))
	}

	if p.folder, err = os.MkdirTemp(os.Getenv("PUBLIC"), "rootcellar test "); err != nil {
		t.Fatal(err)
	}
	p.tests = filepath.Join(p.folder, "tests.exe")
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{program: filepath.Join(p.folder, "rootcellar.exe"), me: p.tests} {
		copyFile(t, from, to)
	}
	p.home = strings.TrimSpace(p.act(0, "home"))
	return p
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err == nil {
		err = os.WriteFile(to, b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (p *person) remove() {
	if p.sid != nil {
		// Windows lets go of the profile a little after the last program has ended.
		for begin := time.Now(); ; time.Sleep(time.Second) {
			ok, _, err := deleteProfile.Call(uintptr(unsafe.Pointer(utf16(p.sid.String()))), 0, 0)
			if ok != 0 || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
				break
			}
			if time.Since(begin) > 30*time.Second {
				p.t.Errorf("the profile is left: %v", err)
				break
			}
		}
	}
	if code, _, _ := netUserDel.Call(0, uintptr(unsafe.Pointer(utf16(p.name)))); code != 0 {
		p.t.Errorf("the account is left: %v", windows.Errno(code))
	}
	if p.folder != "" {
		if err := os.RemoveAll(p.folder); err != nil {
			p.t.Error(err)
		}
	}
}

// process is a program that the person runs.
type process struct {
	handle windows.Handle
	output *terminal
	copied chan struct{} // closed when all output is there
}

func (p *person) start(command ...string) *process {
	p.t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		p.t.Fatal(err)
	}
	defer w.Close()
	if err := windows.SetHandleInformation(windows.Handle(w.Fd()), windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		p.t.Fatal(err)
	}
	si := windows.StartupInfo{Flags: windows.STARTF_USESTDHANDLES, StdOutput: windows.Handle(w.Fd()), StdErr: windows.Handle(w.Fd())}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	const withProfile = 1
	// Without an environment, the program gets that of the person.
	ok, _, err := createProcessWithLogon.Call(uintptr(unsafe.Pointer(utf16(p.name))), uintptr(unsafe.Pointer(utf16("."))),
		uintptr(unsafe.Pointer(utf16(p.password))), withProfile, 0, uintptr(unsafe.Pointer(utf16(windows.ComposeCommandLine(command)))),
		windows.CREATE_NO_WINDOW, 0, uintptr(unsafe.Pointer(utf16(p.folder))), uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
	if ok == 0 {
		r.Close()
		p.t.Fatalf("%q was not started: %v", command, err)
	}
	windows.CloseHandle(pi.Thread)
	started := &process{handle: pi.Process, output: &terminal{}, copied: make(chan struct{})}
	go func() {
		defer close(started.copied)
		defer r.Close()
		io.Copy(started.output, r)
	}()
	return started
}

func (r *process) kill() {
	windows.TerminateProcess(r.handle, 1)
	windows.WaitForSingleObject(r.handle, 10_000)
	windows.CloseHandle(r.handle)
}

// run runs a program as the person until it ends.
func (p *person) run(command ...string) (code int, output string) {
	p.t.Helper()
	r := p.start(command...)
	defer windows.CloseHandle(r.handle)
	if event, err := windows.WaitForSingleObject(r.handle, 3*60*1000); err != nil || event != windows.WAIT_OBJECT_0 {
		windows.TerminateProcess(r.handle, 1)
		p.t.Fatalf("%q did not end:\n%s", command, r.output)
	}
	var exit uint32
	if err := windows.GetExitCodeProcess(r.handle, &exit); err != nil {
		p.t.Fatal(err)
	}
	select {
	case <-r.copied:
	case <-time.After(5 * time.Second): // something else holds the pipe
	}
	return int(exit), strings.ReplaceAll(r.output.String(), "\r\n", "\n")
}

// types runs a line in PowerShell as the person, and compares the exit code and parts of
// what it says.
func (p *person) types(code int, line string, texts ...string) string {
	p.t.Helper()
	begin := time.Now()
	got, output := p.run("powershell", "-NoProfile", "-Command", line+"; exit $LASTEXITCODE")
	p.t.Logf("the person typed %s, which took %s", line, time.Since(begin).Round(100*time.Millisecond))
	if got != code {
		p.t.Fatalf("exit code %d, want %d:\n%s", got, code, output)
	}
	for _, text := range texts {
		if !strings.Contains(output, text) {
			p.t.Fatalf("it does not say %q:\n%s", text, output)
		}
	}
	return output
}

// act does one of personActs as the person.
func (p *person) act(code int, args ...string) string {
	p.t.Helper()
	got, output := p.run(append([]string{p.tests, "person-" + args[0]}, args[1:]...)...)
	if got != code {
		p.t.Fatalf("%q: exit code %d, want %d:\n%s", args, got, code, output)
	}
	return output
}

func init() {
	for name, act := range personActs {
		acts["person-"+name] = func(args []string) int {
			if err := act(args); err != nil {
				fmt.Println(err)
				return 1
			}
			return 0
		}
	}
}

var personActs = map[string]func(args []string) error{
	"home": func([]string) error {
		home, err := os.UserHomeDir()
		fmt.Println(home)
		return err
	},
	// setup fills in the configuration of the usual data folder, and answers what setup asks.
	"setup": func(args []string) error {
		dir, err := datadir.Default()
		if err != nil {
			return err
		}
		if err := os.WriteFile(dir.Config(), []byte(args[0]), 0o600); err != nil {
			return err
		}
		screen := &terminal{w: &world{}}
		p := command.New()
		p.In, p.Out, p.Err = screen, screen, screen
		code := p.Main(context.Background(), []string{"setup"})
		fmt.Println(recoveryCode.ReplaceAllString(screen.String(), "***"))
		if code != 0 {
			return fmt.Errorf("exit code %d", code)
		}
		return nil
	},
	// hold makes a file and keeps it open.
	"hold": func(args []string) error {
		if err := os.WriteFile(args[0], []byte(args[1]), 0o600); err != nil {
			return err
		}
		if _, err := openAlone(args[0]); err != nil {
			return err
		}
		fmt.Println("it is open")
		time.Sleep(15 * time.Minute) // or until the test ends it
		return nil
	},
	// break tries what would let the person run a program as SYSTEM. args are the folder
	// with the program, and files in it.
	"break": func(args []string) error {
		var errs []error
		denied := func(what string, err error) {
			if !errors.Is(err, os.ErrPermission) {
				errs = append(errs, fmt.Errorf("%s: got %v, want no access", what, err))
			}
		}
		folder := args[0]
		denied("make a file", os.WriteFile(filepath.Join(folder, "new.dll"), nil, 0o600))
		denied("make a folder", os.Mkdir(filepath.Join(folder, "new"), 0o700))
		denied("rename the folder", os.Rename(folder, folder+" 2"))
		for n, path := range args[1:] {
			// It may be running, which Windows also refuses, so the rights are asked for alone.
			for _, right := range []uint32{windows.WRITE_DAC, windows.WRITE_OWNER, windows.DELETE, windows.FILE_WRITE_DATA} {
				h, err := windows.CreateFile(utf16(path), right, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
					windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
				if err == nil {
					windows.CloseHandle(h)
				}
				denied(fmt.Sprintf("file %d with the right %#x", n+1, right), err)
			}
		}
		manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
		if err != nil {
			return err
		}
		defer windows.CloseServiceHandle(manager)
		for _, right := range []uint32{windows.SERVICE_CHANGE_CONFIG, windows.DELETE, windows.WRITE_DAC, windows.WRITE_OWNER} {
			s, err := windows.OpenService(manager, utf16("Rootcellar"), right)
			if err == nil {
				windows.CloseServiceHandle(s)
			}
			denied(fmt.Sprintf("the service with the right %#x", right), err)
		}
		return errors.Join(errs...)
	},
}
