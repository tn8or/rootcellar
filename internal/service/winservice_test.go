// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
)

// windowsPC is a computer with Windows' service manager, and a downloaded program.
type windowsPC struct {
	winService
	t        *testing.T
	download string // the program that runs
	user     bool   // not an administrator
	service  winState
	owner    string // the person who may start and stop it
	slow     int    // how many looks a start or stop takes
	left     int    // of slow
	fails    map[string]error
	inPath   []string
	did      []string
	later    []string // what is removed at the next restart
	inUse    []string // what cannot be removed now
	paused   time.Duration
	uptime   time.Duration
	onPause  func()
}

func newWindowsPC(t *testing.T) *windowsPC {
	dir := t.TempDir()
	pc := &windowsPC{t: t, download: filepath.Join(dir, "Downloads", "rootcellar (1).exe"), fails: map[string]error{}}
	if err := os.Mkdir(filepath.Dir(pc.download), 0o700); err != nil {
		t.Fatal(err)
	}
	pc.write(pc.download, "new")
	pc.winService = winService{
		folder:        filepath.Join(dir, "Program Files", "Rootcellar"),
		administrator: func() bool { return !pc.user },
		executable:    func() (string, error) { return pc.download, nil },
		makeFolder: func(path string) error {
			pc.note("folder")
			return errors.Join(pc.fails["folder"], os.MkdirAll(path, 0o700))
		},
		check:  func(string) error { return pc.note("check") },
		remove: pc.removeAll,
		removeLater: func(path string) error {
			pc.later = append(pc.later, path)
			return pc.fails["later"]
		},
		services: pc,
		uptime:   func() time.Duration { return pc.uptime },
		path:     pathOf{pc},
		rename: func(from, to string) error {
			if strings.HasSuffix(to, programExe) && !strings.HasPrefix(filepath.Base(filepath.Dir(to)), workPrefix) {
				if err := pc.note("replace"); err != nil {
					return err
				}
			}
			return os.Rename(from, to)
		},
		pause: func(ctx context.Context, d time.Duration) error {
			pc.paused += d
			if pc.onPause != nil {
				pc.onPause()
			}
			return ctx.Err()
		},
	}
	return pc
}

// pathOf is the PATH of a windowsPC.
type pathOf struct{ pc *windowsPC }

func (p pathOf) add(folder string) error {
	if err := p.pc.fails["path"]; err != nil {
		return err
	}
	p.pc.inPath = append(p.remaining(folder), folder)
	return nil
}

func (p pathOf) remove(folder string) error {
	p.pc.inPath = p.remaining(folder)
	return p.pc.fails["path"]
}

func (p pathOf) remaining(folder string) []string {
	return slices.DeleteFunc(p.pc.inPath, func(f string) bool { return f == folder })
}

func (pc *windowsPC) write(path, content string) {
	pc.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		pc.t.Fatal(err)
	}
}

func (pc *windowsPC) note(what string) error {
	pc.did = append(pc.did, what)
	return pc.fails[what]
}

// removeAll does not remove what is in use, as on Windows.
func (pc *windowsPC) removeAll(path string) error {
	blocked := false
	err := filepath.Walk(path, func(name string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, err := os.ReadFile(name)
		if err == nil && slices.Contains(pc.inUse, string(b)) {
			blocked = true
			return nil
		}
		return os.Remove(name)
	})
	if err != nil {
		return err
	}
	if blocked {
		return fmt.Errorf("%s is in use", path)
	}
	return os.RemoveAll(path)
}

func (pc *windowsPC) state() (winState, error) {
	if pc.left > 0 {
		if pc.left--; pc.left == 0 {
			switch pc.service.phase {
			case starting:
				pc.service.phase = running
			case stopping:
				pc.service.phase = stopped
			}
		}
	}
	return pc.service, pc.fails["state"]
}

func (pc *windowsPC) save(command []string, user string) error {
	if err := pc.note("save"); err != nil {
		return err
	}
	pc.service.installed, pc.service.command, pc.owner = true, command, user
	return nil
}

func (pc *windowsPC) delete() error {
	if err := pc.note("delete"); err != nil {
		return err
	}
	pc.service = winState{}
	return nil
}

func (pc *windowsPC) start() error {
	if err := pc.note("start"); err != nil {
		return err
	}
	pc.service.crashed = false
	pc.service.phase, pc.left = running, pc.slow
	if pc.slow > 0 {
		pc.service.phase = starting
	}
	return nil
}

func (pc *windowsPC) stop() error {
	if err := pc.note("stop"); err != nil {
		return err
	}
	pc.service.phase, pc.left = stopped, pc.slow
	if pc.slow > 0 {
		pc.service.phase = stopping
	}
	return nil
}

func (pc *windowsPC) program() string { return filepath.Join(pc.folder, "rootcellar.exe") }

func (pc *windowsPC) wantProgram(want string) {
	pc.t.Helper()
	if b, err := os.ReadFile(pc.program()); err != nil || string(b) != want {
		pc.t.Errorf("the installed program is %q, %v, want %q", b, err, want)
	}
}

func (pc *windowsPC) wantDid(want ...string) {
	pc.t.Helper()
	if !slices.Equal(pc.did, want) {
		pc.t.Errorf("did %q, want %q", pc.did, want)
	}
	pc.did = nil
}

func TestWindowsInstall(t *testing.T) {
	pc := newWindowsPC(t)
	pc.slow = 3
	if status, err := pc.Query(); status != (Status{}) || err != nil {
		t.Errorf("before: %+v, %v", status, err)
	}
	const user = "S-1-5-21-1-2-3-1001"
	approved := datadir.Approval{Folder: `D:\my data`, Person: user}
	installed, err := pc.Install(t.Context(), Job{DataDir: `D:\my data`, Approved: approved})
	if err != nil || installed != (Installed{Program: pc.program()}) {
		t.Fatalf("%+v, %v", installed, err)
	}
	pc.wantProgram("new")
	pc.wantDid("folder", "replace", "check", "save")
	wantOnly(t, pc.folder, "approved.json", "rootcellar.exe")
	if got, err := readApproval(pc.folder); err != nil || got != approved {
		t.Errorf("approved %+v, %v", got, err)
	}
	if !slices.Equal(pc.inPath, []string{pc.folder}) {
		t.Errorf("PATH has %q", pc.inPath)
	}
	if want := []string{pc.program(), "run", "--data-dir", `D:\my data`}; !slices.Equal(pc.service.command, want) || pc.owner != user {
		t.Errorf("the service is %q for %s, want %q", pc.service.command, pc.owner, want)
	}
	status := Status{Installed: true, DataDir: `D:\my data`, Folder: pc.folder}
	if got, err := pc.Query(); got != status || err != nil {
		t.Errorf("installed: %+v, %v", got, err)
	}
	for range 2 { // the second time, there is nothing to do
		if err := pc.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	pc.wantDid("start")
	status.Running = true
	if got, err := pc.Query(); got != status || err != nil {
		t.Errorf("started: %+v, %v", got, err)
	}

	// A newer one replaces it when it has stopped, for the default data folder.
	pc.write(pc.download, "newer")
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	pc.wantProgram("newer")
	pc.wantDid("folder", "stop", "replace", "check", "save")
	wantOnly(t, pc.folder, "approved.json", "rootcellar.exe")
	if got, err := readApproval(pc.folder); err != nil || got != (datadir.Approval{}) {
		t.Errorf("approved %+v, %v", got, err)
	}
	if got, err := pc.Query(); got != (Status{Installed: true, Folder: pc.folder}) || err != nil {
		t.Errorf("again: %+v, %v", got, err)
	}

	// From the installed program, only the service is written.
	pc.download = pc.program()
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	pc.wantProgram("newer")
	pc.wantDid("folder", "check", "save")
}

func TestWindowsNeedsAnAdministrator(t *testing.T) {
	pc := newWindowsPC(t)
	pc.user = true
	_, install := pc.Install(t.Context(), Job{})
	for _, err := range []error{pc.Check(), install, pc.Uninstall(t.Context())} {
		if !errors.Is(err, ErrNotAdministrator) || !strings.Contains(err.Error(), "Nothing was changed") {
			t.Errorf("got %v", err)
		}
	}
	pc.wantDid()
	if exists(pc.folder) {
		t.Error("the folder was made")
	}
	// But a person can start and stop it, if Windows lets them.
	pc.service.installed = true
	if err := errors.Join(pc.Start(t.Context()), pc.Stop(t.Context())); err != nil {
		t.Error(err)
	}
	pc.wantDid("start", "stop")
}

func TestWindowsInstallFails(t *testing.T) {
	broken := errors.New("broken")
	for step, did := range map[string][]string{
		"folder":  {"folder"},
		"stop":    {"folder", "stop"},
		"replace": {"folder", "stop", "replace", "replace"}, // and the old one is put back
		"check":   {"folder", "stop", "replace", "check"},
		"save":    {"folder", "stop", "replace", "check", "save"},
	} {
		pc := newWindowsPC(t)
		if err := os.MkdirAll(pc.folder, 0o700); err != nil {
			t.Fatal(err)
		}
		pc.write(pc.program(), "old")
		pc.service = winState{installed: true, phase: running}
		pc.fails[step] = broken
		if step == "replace" { // only the first time
			rename := pc.rename
			pc.rename = func(from, to string) error {
				err := rename(from, to)
				if err != nil {
					delete(pc.fails, step)
				}
				return err
			}
		}
		if _, err := pc.Install(t.Context(), Job{}); !errors.Is(err, broken) || errors.Is(err, ErrNoApp) {
			t.Errorf("%s: got %v", step, err)
		}
		pc.wantDid(did...)
		if step == "replace" {
			pc.wantProgram("old")
			wantOnly(t, pc.folder, "rootcellar.exe")
		}
	}
}

// The old program may still run, as somebody looks at the status with it.
func TestWindowsReplacesAProgramThatRuns(t *testing.T) {
	pc := newWindowsPC(t)
	if err := os.MkdirAll(pc.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	pc.write(pc.program(), "old")
	pc.inUse = []string{"old"}
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	pc.wantProgram("new")
	pc.inUse = nil
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	wantOnly(t, pc.folder, "approved.json", "rootcellar.exe")
}

func TestWindowsUninstall(t *testing.T) {
	pc := newWindowsPC(t)
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	restic := filepath.Join(pc.folder, "restic")
	if err := os.Mkdir(restic, 0o700); err != nil {
		t.Fatal(err)
	}
	pc.write(filepath.Join(restic, "restic.exe"), "restic")
	pc.service.phase = running
	pc.did = nil
	for range 2 { // a second time does no harm
		if err := pc.Uninstall(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(pc.inPath) > 0 {
			t.Errorf("PATH has %q", pc.inPath)
		}
		if exists(pc.folder) || len(pc.later) > 0 {
			t.Errorf("the folder is left, and %q for later", pc.later)
		}
		if status, err := pc.Query(); status != (Status{}) || err != nil {
			t.Errorf("%+v, %v", status, err)
		}
	}
	pc.wantDid("stop", "delete")
}

// The program that runs cannot be removed, and must not take a newer one with it when
// Windows removes it.
func TestWindowsUninstallFromTheInstalledProgram(t *testing.T) {
	pc := newWindowsPC(t)
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	pc.write(filepath.Join(pc.folder, "ssh.log"), "log")
	pc.inUse = []string{"new"}
	if err := pc.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if exists(pc.program()) || exists(filepath.Join(pc.folder, "ssh.log")) {
		t.Error("the program is still in its place")
	}
	if len(pc.later) != 3 || filepath.Dir(pc.later[0]) != pc.later[1] || filepath.Dir(pc.later[1]) != pc.folder || pc.later[2] != pc.folder {
		t.Fatalf("%q is removed later", pc.later)
	}
	if b, err := os.ReadFile(pc.later[0]); err != nil || string(b) != "new" {
		t.Errorf("%s has %q, %v", pc.later[0], b, err)
	}

	// What else is left is told.
	pc = newWindowsPC(t)
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	pc.write(filepath.Join(pc.folder, "other"), "other")
	pc.inUse = []string{"other"}
	if err := pc.Uninstall(t.Context()); err == nil || !strings.Contains(err.Error(), pc.folder) || !strings.Contains(err.Error(), "no longer runs") {
		t.Errorf("got %v", err)
	}
	if pc.service.installed {
		t.Error("the service is left")
	}
}

// The program works without it.
func TestWindowsPathCannotBeChanged(t *testing.T) {
	pc := newWindowsPC(t)
	broken := errors.New("broken")
	pc.fails["path"] = broken
	if installed, err := pc.Install(t.Context(), Job{}); err != nil || !errors.Is(installed.NoPath, broken) || !pc.service.installed {
		t.Errorf("%+v, %v", installed, err)
	}
	if err := pc.Uninstall(t.Context()); !errors.Is(err, broken) || !strings.Contains(err.Error(), "no longer runs") || !strings.Contains(err.Error(), pc.folder) {
		t.Errorf("got %v", err)
	}
	if exists(pc.folder) || pc.service.installed {
		t.Error("it is still there")
	}
}

// The old program could not be put back.
func TestWindowsLeavesNoProgram(t *testing.T) {
	pc := newWindowsPC(t)
	if err := os.MkdirAll(pc.folder, 0o700); err != nil {
		t.Fatal(err)
	}
	pc.write(pc.program(), "old")
	pc.fails["replace"] = errors.New("broken")
	if _, err := pc.Install(t.Context(), Job{}); !errors.Is(err, ErrNoApp) || !strings.Contains(err.Error(), "The program that was there") {
		t.Errorf("got %v", err)
	}
}

func TestApprovalIsRead(t *testing.T) {
	dir := t.TempDir()
	if _, err := readApproval(dir); err == nil || !strings.Contains(err.Error(), "rootcellar install") {
		t.Errorf("without one: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, approvalFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readApproval(dir); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("a damaged one: %v", err)
	}
}

// Windows starts it a little after the computer.
func TestWindowsHasNotStartedItYet(t *testing.T) {
	pc := newWindowsPC(t)
	for _, tc := range []struct {
		state  winState
		uptime time.Duration
		soon   bool
	}{
		{winState{installed: true, waits: true}, time.Minute, true},
		{winState{installed: true, waits: true}, time.Hour, false},
		{winState{installed: true}, time.Minute, false}, // a person has stopped it
		{winState{installed: true, waits: true, phase: starting}, time.Minute, false},
	} {
		pc.service, pc.uptime = tc.state, tc.uptime
		if got, err := pc.Query(); err != nil || got.Soon != tc.soon {
			t.Errorf("%+v after %v: %+v, %v", tc.state, tc.uptime, got, err)
		}
	}
}

func TestWindowsStartAndStop(t *testing.T) {
	t.Run("while it stops", func(t *testing.T) {
		pc := newWindowsPC(t)
		pc.service = winState{installed: true, phase: stopping}
		pc.left = 3
		if err := pc.Start(t.Context()); err != nil || pc.service.phase != running {
			t.Errorf("%v, %+v", err, pc.service)
		}
		pc.wantDid("start")
	})
	t.Run("while it starts", func(t *testing.T) {
		pc := newWindowsPC(t)
		pc.service = winState{installed: true, phase: starting}
		pc.left = 3
		if err := pc.Stop(t.Context()); err != nil || pc.service.phase != stopped {
			t.Errorf("%v, %+v", err, pc.service)
		}
		pc.wantDid("stop")
	})
	t.Run("it ends at once", func(t *testing.T) {
		pc := newWindowsPC(t)
		pc.service, pc.slow = winState{installed: true}, 5
		pc.onPause = func() { pc.service.phase = stopped }
		if err := pc.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "ended at once") {
			t.Errorf("got %v", err)
		}
		pc.wantDid("start")
	})
	t.Run("it never stops", func(t *testing.T) {
		pc := newWindowsPC(t)
		pc.service, pc.slow = winState{installed: true, phase: running}, 1_000_000
		if err := pc.Stop(t.Context()); err == nil || !strings.Contains(err.Error(), "did not stop") || pc.paused > 2*time.Minute {
			t.Errorf("got %v after %v", err, pc.paused)
		}
	})
	t.Run("Ctrl-C", func(t *testing.T) {
		pc := newWindowsPC(t)
		pc.service, pc.slow = winState{installed: true, phase: running}, 1_000_000
		ctx, cancel := context.WithCancel(t.Context())
		pc.onPause = cancel
		if err := pc.Stop(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
	})
	// Windows starts it again a minute after a crash, also if it was told to stop meanwhile.
	t.Run("after a crash", func(t *testing.T) {
		pc := newWindowsPC(t)
		pc.service = winState{installed: true, crashed: true}
		if status, err := pc.Query(); err != nil || !status.Running {
			t.Errorf("%+v, %v", status, err)
		}
		pc.onPause = func() {
			if pc.service.crashed && pc.paused > time.Minute {
				pc.service.crashed, pc.service.phase = false, running
			}
		}
		if err := pc.Stop(t.Context()); err != nil || pc.service.phase != stopped {
			t.Errorf("%v, %+v", err, pc.service)
		}
		pc.wantDid("stop")

		pc.service, pc.paused, pc.onPause = winState{installed: true, crashed: true}, 0, nil
		if err := pc.Stop(t.Context()); err != nil || pc.paused > 2*time.Minute { // it was not started again
			t.Errorf("%v after %v", err, pc.paused)
		}
	})
}

func TestBuildVersion(t *testing.T) {
	if got := buildVersion(filepath.Join(t.TempDir(), "none")); got != "" {
		t.Errorf("no file: %q", got)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got := buildVersion(program); strings.Contains(got, "devel") {
		t.Errorf("a test: %q", got)
	}
}

// What an administrator reports is only for the one who asked with the same ID.
func TestWindowsReport(t *testing.T) {
	pc := newWindowsPC(t)
	if text, err := pc.Reported("a"); err == nil {
		t.Errorf("nothing was reported, but got %q", text)
	}
	if err := pc.Report("a", "no <room>\nhere"); err != nil {
		t.Fatal(err)
	}
	pc.user = true // the person with the window
	if text, err := pc.Reported("a"); err != nil || text != "no <room>\nhere" {
		t.Errorf("%q, %v", text, err)
	}
	for _, id := range []string{"b", ""} {
		if text, err := pc.Reported(id); err == nil {
			t.Errorf("%q gets %q", id, text)
		}
	}
	if err := pc.Report("a", "mine"); !errors.Is(err, ErrNotAdministrator) {
		t.Errorf("a person can report: %v", err)
	}
	pc.user = false
	pc.fails["folder"] = errors.New("others can change it")
	if err := pc.Report("b", "x"); err == nil {
		t.Error("it reports to a folder that is not safe")
	}
}

func TestWindowsCopies(t *testing.T) {
	pc := newWindowsPC(t)
	if got, err := pc.Copies(pc.download); err != nil || got.This.Path != pc.download || got.Placed != nil {
		t.Errorf("%+v, %v", got, err)
	}
	if _, err := pc.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	if got, err := pc.Copies(pc.download); err != nil || !slices.Equal(got.Placed, []Copy{{Path: pc.program()}}) {
		t.Errorf("installed: %+v, %v", got, err)
	}
	if got, err := pc.Copies(pc.program()); err != nil || len(got.Placed) != 1 || !got.Placed[0].Same {
		t.Errorf("from there: %+v, %v", got, err)
	}
}
