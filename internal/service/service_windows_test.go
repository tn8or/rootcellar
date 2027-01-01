// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"

	"github.com/tn8or/rootcellar/internal/account"
)

// hosting is a host that is asked to stop, and what it tells Windows.
type hosting struct {
	t        *testing.T
	requests chan svc.ChangeRequest
	status   chan svc.Status
	ended    chan uint32
}

func newHosting(t *testing.T, run func(context.Context) int) hosting {
	h := hosting{t, make(chan svc.ChangeRequest), make(chan svc.Status), make(chan uint32)}
	go func() {
		_, code := host{run: run, again: 20 * time.Millisecond, beat: 10 * time.Millisecond}.Execute(nil, h.requests, h.status)
		h.ended <- code
	}()
	if s := <-h.status; s.State != svc.Running || s.Accepts != svc.AcceptStop|svc.AcceptShutdown|svc.AcceptPreShutdown {
		t.Errorf("at first %+v", s)
	}
	return h
}

func (h hosting) wantEnd() {
	h.t.Helper()
	for {
		select {
		case <-h.status:
		case code := <-h.ended:
			if code != 0 {
				h.t.Errorf("ended with %d", code)
			}
			return
		case <-time.After(10 * time.Second):
			h.t.Fatal("it goes on")
		}
	}
}

func TestHostStops(t *testing.T) {
	for _, cmd := range []svc.Cmd{svc.Stop, svc.Shutdown, svc.PreShutdown} {
		began, finish := make(chan struct{}), make(chan struct{})
		h := newHosting(t, func(ctx context.Context) int {
			close(began)
			<-ctx.Done()
			<-finish // as when it saves the state
			return 1
		})
		<-began
		h.requests <- svc.ChangeRequest{Cmd: svc.Interrogate}
		if s := <-h.status; s.State != svc.Running {
			t.Errorf("asked how it is: %+v", s)
		}
		h.requests <- svc.ChangeRequest{Cmd: cmd}
		var last uint32
		for range 3 {
			s := <-h.status
			if s.State != svc.StopPending || s.Accepts != 0 || s.WaitHint == 0 || last > 0 && s.CheckPoint <= last {
				t.Errorf("stopping: %+v after %d", s, last)
			}
			last = s.CheckPoint
		}
		close(finish)
		h.wantEnd()
	}
}

func TestHostRunsAgainAfterAFailure(t *testing.T) {
	runs := make(chan int)
	n := 0
	h := newHosting(t, func(ctx context.Context) int {
		n++
		runs <- n
		if n == 3 {
			<-ctx.Done()
		}
		return 1
	})
	for want := 1; want <= 3; want++ {
		if got := <-runs; got != want {
			t.Errorf("run %d, want %d", got, want)
		}
	}
	h.requests <- svc.ChangeRequest{Cmd: svc.Stop}
	h.wantEnd()
}

func TestServiceAccess(t *testing.T) {
	const user = "S-1-5-21-1-2-3-1001"
	for who, entries := range map[string]uint16{"": 4, user: 5} {
		if list, err := serviceAccess(who); err != nil || list.AceCount != entries {
			t.Errorf("%q: %+v, %v", who, list, err)
		}
	}
	if _, err := serviceAccess(user + ")(A;;GA;;;WD"); err == nil {
		t.Error("a person who is not one is accepted")
	}
}

func TestNoService(t *testing.T) {
	m := serviceManager("Rootcellar-not-there")
	if state, err := m.state(); err != nil || state.installed {
		t.Errorf("%+v, %v", state, err)
	}
	if err := m.delete(); err != nil {
		t.Error(err)
	}
	if Hosted() || ToolsDir() != "" {
		t.Error("a test is not the service")
	}
}

func TestMakeProgramFolder(t *testing.T) {
	if !account.IsAdministrator() {
		t.Skip("needs an administrator")
	}
	path := filepath.Join(t.TempDir(), "Rootcellar")
	for range 2 {
		if err := makeProgramFolder(path); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "file"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("icacls", path, "/grant", "*S-1-5-32-545:(OI)(CI)M").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := makeProgramFolder(path); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("everybody can change it, but got %v", err)
	}
}

// freeLetter returns a drive that is not there.
func freeLetter(t *testing.T) string {
	t.Helper()
	for letter := 'Z'; letter > 'C'; letter-- {
		drive := string(letter) + ":"
		root, err := windows.UTF16PtrFromString(drive + `\`)
		if err != nil {
			t.Fatal(err)
		}
		if windows.GetDriveType(root) == windows.DRIVE_NO_ROOT_DIR && savedShare(drive[:1], "") == "" {
			return drive
		}
	}
	t.Skip("all drive letters are in use")
	return ""
}

func TestUnshared(t *testing.T) {
	want := func(path, user, better string, unshared bool) {
		t.Helper()
		if got, ok := Unshared(path, user); got != better || ok != unshared {
			t.Errorf("%s for %q: %q, %v, want %q, %v", path, user, got, ok, better, unshared)
		}
	}
	dir, drive := t.TempDir(), freeLetter(t)
	want(dir, "", "", false)
	want(`\\server\share\photos`, "", "", false)
	want(drive+`\photos`, "", "", true) // no such drive

	if out, err := exec.Command("subst", drive, dir).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want(drive+`\photos`, "", filepath.Join(dir, "photos"), true)
	if out, err := exec.Command("subst", drive, "/D").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}

	// A drive that the person has connected, which a window for an administrator does not
	// show.
	me, err := account.Current()
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, `Network\`+drive[:1], registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, `Network\`+drive[:1])
	defer key.Close()
	if err := key.SetStringValue("RemotePath", `\\server\share`); err != nil {
		t.Fatal(err)
	}
	want(drive+`\photos`, "", `\\server\share\photos`, true)
	want(drive+`\photos`, me.ID, `\\server\share\photos`, true)
	want(dir, me.ID, "", false)
}

func TestComputerPath(t *testing.T) {
	const test, ours = `Software\Rootcellar test`, `C:\Program Files\Rootcellar`
	key, _, err := registry.CreateKey(registry.CURRENT_USER, test, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, test)
	defer key.Close()
	told := 0
	p := computerPath{registry.CURRENT_USER, test, func() { told++ }}
	want := func(kind uint32, value string) {
		t.Helper()
		if got, gotKind, err := key.GetStringValue("Path"); err != nil || got != value || gotKind != kind {
			t.Errorf("got %q of type %d, %v, want %q of type %d", got, gotKind, err, value, kind)
		}
	}
	const before = `%SystemRoot%\system32;C:\Gründe;`
	for kind, set := range map[uint32]func(string, string) error{registry.SZ: key.SetStringValue, registry.EXPAND_SZ: key.SetExpandStringValue} {
		if err := set("Path", before); err != nil {
			t.Fatal(err)
		}
		told = 0
		for range 2 {
			if err := p.add(ours); err != nil {
				t.Fatal(err)
			}
			want(kind, before+";"+ours)
		}
		for range 2 {
			if err := p.remove(ours); err != nil {
				t.Fatal(err)
			}
			want(kind, before)
		}
		if told != 2 {
			t.Errorf("told %d times", told)
		}
	}

	// One that is not read as it is stays.
	bad := []byte{'a', 0, 0, 0, 'b', 0, 0, 0}
	if err := key.SetBinaryValue("Path", bad); err != nil {
		t.Fatal(err)
	}
	if err := p.add(ours); err == nil {
		t.Error("changed what is not a text")
	}
	if got, _, err := key.GetBinaryValue("Path"); err != nil || string(got) != string(bad) {
		t.Errorf("it is %q, %v", got, err)
	}
	if err := key.DeleteValue("Path"); err != nil {
		t.Fatal(err)
	}
	if err := p.add(ours); err == nil {
		t.Error("made a PATH where there was none")
	}
	tellEnvironment() // returns
}
