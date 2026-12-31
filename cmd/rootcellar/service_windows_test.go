// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
)

// installation is a Rootcellar that runs as a service on this computer.
type installation struct {
	*world
	download string // the program to install from, in ROOTCELLAR_APP
	folder   string // where it is installed
	program  string
}

// newInstallation makes a setup in the home folder, with the program in this test. It
// refuses if the computer has a Rootcellar, as there can only be one.
func newInstallation(t *testing.T) *installation {
	if os.Getenv("ROOTCELLAR_SERVICE_TEST") != "1" {
		t.Skip("it installs a service. Set ROOTCELLAR_SERVICE_TEST=1 and ROOTCELLAR_APP if you want that")
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	i := &installation{download: os.Getenv("ROOTCELLAR_APP"), folder: filepath.Join(programs, "Rootcellar")}
	i.program = filepath.Join(i.folder, "rootcellar.exe")
	if _, err := os.Stat(i.download); err != nil {
		t.Fatalf("ROOTCELLAR_APP must be the program: %v", err)
	}
	if _, err := os.Lstat(i.folder); err == nil {
		t.Fatalf("Rootcellar is installed on this computer, and the test would replace it: %s", i.folder)
	}
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Fatalf("Rootcellar is a service on this computer: %+v, %v", status, err)
	}

	dir, err := os.MkdirTemp(home, "rootcellar service test ")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The context of the test has ended.
		if err := service.New().Uninstall(context.Background()); err != nil {
			t.Error(err)
		}
		for _, path := range []string{dir, i.folder} {
			if err := os.RemoveAll(path); err != nil {
				t.Error(err)
			}
		}
	})
	i.world = &world{t: t, dir: dir, data: datadir.Dir(filepath.Join(dir, "data & more")), docs: filepath.Join(dir, "My docs")}
	for _, d := range []string{i.docs, filepath.Join(dir, "disk")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// ~ is right only if SYSTEM reads it as the home folder of this person.
	below := "~/" + filepath.Base(dir)
	i.configure("target: '" + below + "/disk/backup'\nfolders: [{path: '" + below + "/My docs'}]\nthreads: 1\n")
	i.write(filepath.Join(i.docs, "note.txt"), "a note")

	screen := &terminal{w: i.world}
	p := newProgram()
	p.In, p.Out, p.Err = screen, screen, screen
	if code := p.Main(t.Context(), []string{"setup", "--data-dir", string(i.data)}); code != 0 {
		t.Fatalf("setup: exit code %d:\n%s", code, recoveryCode.ReplaceAllString(screen.String(), "***"))
	}
	return i
}

// say runs a program, and returns what it says.
func (i *installation) say(program string, code int, args []string, texts ...string) string {
	i.t.Helper()
	ctx, cancel := context.WithTimeout(i.t.Context(), 3*time.Minute)
	defer cancel()
	begin := time.Now()
	cmd := exec.CommandContext(ctx, program, append([]string{"--data-dir", string(i.data)}, args...)...)
	b, err := cmd.CombinedOutput()
	i.t.Logf("%q took %s", args, time.Since(begin).Round(100*time.Millisecond))
	if got := cmd.ProcessState.ExitCode(); got != code {
		i.fatalf("%q: exit code %d, want %d: %v\n%s", args, got, code, err, b)
	}
	for _, text := range texts {
		if !strings.Contains(string(b), text) {
			i.fatalf("%q does not say %q:\n%s", args, text, b)
		}
	}
	return string(b)
}

func (i *installation) log() string {
	b, _ := os.ReadFile(i.data.Log())
	return string(b)
}

// fatalf also tells how the service is, and what its log says.
func (i *installation) fatalf(format string, args ...any) {
	i.t.Helper()
	i.t.Errorf(format, args...)
	status, err := service.New().Query()
	i.t.Fatalf("The service: %+v, %v\nThe log:\n%s", status, err, i.log())
}

func (i *installation) waitUntil(what string, limit time.Duration, done func() bool) {
	i.t.Helper()
	for begin := time.Now(); !done(); time.Sleep(200 * time.Millisecond) {
		if time.Since(begin) > limit {
			i.fatalf("it never happened: %s", what)
		}
	}
}

// done counts the backups in the log that ended well.
func (i *installation) done() int { return strings.Count(i.log(), " was backed up: ") }

// pid returns the process of the service.
func (i *installation) pid() int {
	i.t.Helper()
	manager, err := mgr.Connect()
	if err != nil {
		i.t.Fatal(err)
	}
	defer manager.Disconnect()
	s, err := manager.OpenService("Rootcellar")
	if err != nil {
		i.t.Fatal(err)
	}
	defer s.Close()
	status, err := s.Query()
	if err != nil {
		i.t.Fatal(err)
	}
	return int(status.ProcessId)
}

func (i *installation) install(program string) string {
	i.t.Helper()
	return i.say(program, 0, words("install"), "now runs in the background, also after a restart", i.docs, "any file on this computer", "\n  "+i.program+"\n")
}

func (i *installation) wantRunning() {
	i.t.Helper()
	i.say(i.program, 0, words("status"), "Rootcellar runs in the background.")
}

// The service makes a backup from a shadow copy that nobody asked for, and does what the
// person asks for.
func TestServiceInstall(t *testing.T) {
	i := newInstallation(t)
	output := i.install(i.download)
	i.waitUntil("a backup", 3*time.Minute, func() bool { return i.done() == 1 })
	i.wantRunning()
	if f := i.state().Folders[i.docs]; !f.Shadowed || f.NoSnapshot != "" {
		i.fatalf("not from a shadow copy: %+v", f)
	}
	if err := datadir.OnlyAdministrators(i.folder); err != nil {
		t.Error(err)
	}
	if found, err := filepath.Glob(filepath.Join(i.folder, "restic", "restic-*.exe")); err != nil || len(found) != 1 {
		t.Errorf("restic is in %q, %v", found, err)
	}

	// The command that install shows works in both kinds of window.
	_, shown, _ := strings.Cut(output, "See how it goes with\n\n  ")
	shown, _, _ = strings.Cut(shown, "\n")
	if !strings.Contains(shown, "Program Files") {
		i.fatalf("install shows the command %q", shown)
	}
	script := filepath.Join(i.dir, "status.cmd")
	i.write(script, "@"+shown+"\r\n")
	for window, args := range map[string][]string{"powershell": {"-NoProfile", "-Command", shown}, "cmd": {"/c", script}} {
		if b, err := exec.Command(window, args...).CombinedOutput(); err != nil || !strings.Contains(string(b), "Rootcellar runs in the background.") {
			t.Errorf("%s does not know %s: %v\n%s", window, shown, err, b)
		}
	}

	i.write(filepath.Join(i.docs, "note.txt"), "another note")
	i.say(i.program, 0, words("backup"), "has been asked to do it")
	i.waitUntil("the backup that was asked for", 3*time.Minute, func() bool { return i.done() == 2 })
	if n := len(shortID.FindAllString(i.say(i.program, 0, []string{"snapshots", i.docs}), -1)); n != 2 {
		t.Errorf("%d snapshots", n)
	}

	i.say(i.download, 0, words("uninstall"), string(i.data))
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Errorf("after uninstall: %+v, %v", status, err)
	}
	if _, err := os.Stat(i.folder); !os.IsNotExist(err) {
		t.Errorf("the program is left: %v", err)
	}
	i.say(i.download, 0, words("status"), `Start it with "rootcellar run"`)
}

func TestServiceControl(t *testing.T) {
	i := newInstallation(t)
	i.install(i.download)
	first := i.pid()
	i.say(i.program, 0, words("stop"), "is stopped")
	if _, held := i.data.Holder(); held || i.pid() != 0 {
		i.fatalf("it runs after stop")
	}
	i.say(i.program, 0, words("status"), "is installed, but stopped")
	i.say(i.program, 0, words("stop"), "is stopped")
	i.say(i.program, 0, words("start"), "is started")
	running := func() bool {
		holder, held := i.data.Holder()
		return held && holder.Command == "run" && holder.Repository == datadir.RepositoryOpened
	}
	i.waitUntil("the start", time.Minute, running)
	i.wantRunning()
	second := i.pid()
	if second == first {
		t.Errorf("process %d again", first)
	}

	// Install again while it runs.
	before, err := os.Stat(i.program)
	if err != nil {
		t.Fatal(err)
	}
	i.install(i.download)
	if after, err := os.Stat(i.program); err != nil || os.SameFile(before, after) {
		t.Errorf("the program was not replaced: %v", err)
	}
	i.wantRunning()

	// Windows starts it again after a crash, and stop is not undone by that.
	kill := func() {
		t.Helper()
		p, err := os.FindProcess(i.pid())
		if err == nil {
			err = p.Kill()
		}
		if err != nil {
			t.Fatal(err)
		}
		i.waitUntil("the end", 10*time.Second, func() bool { return i.pid() == 0 })
	}
	kill()
	begin := time.Now()
	i.say(i.program, 0, words("status"), "has started in the background, but does not back up yet")
	i.waitUntil("Windows starts it again", 90*time.Second, running)
	t.Logf("Windows started it again after %s", time.Since(begin).Round(time.Second))
	kill()
	i.say(i.program, 0, words("stop"), "is stopped")
	time.Sleep(5 * time.Second)
	if i.pid() != 0 {
		t.Error("it runs again after stop")
	}

	// The installed program cannot remove itself.
	i.say(i.program, 0, words("uninstall"), "when the computer is restarted", i.folder)
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Errorf("after uninstall: %+v, %v", status, err)
	}
	if _, err := os.Stat(i.program); !os.IsNotExist(err) {
		t.Errorf("the program is still in its place: %v", err)
	}
	i.install(i.download) // before the restart
	i.wantRunning()
}
