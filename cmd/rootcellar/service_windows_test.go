// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/tn8or/rootcellar/internal/command"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
)

// installation is a Rootcellar that runs as a service on this computer.
type installation struct {
	*world
	download string // the program to install from, in ROOTCELLAR_APP
	folder   string // where it is installed
	program  string
	disk     string // the folder with the backups, in newInstallation
}

// largeBackup is long enough to be stopped halfway.
const largeBackup = 2 << 30

// newComputer refuses if the computer has a Rootcellar, as there can only be one. After the
// test, it has none.
func newComputer(t *testing.T) *installation {
	if os.Getenv("ROOTCELLAR_SERVICE_TEST") != "1" {
		t.Skip("it installs a service. Set ROOTCELLAR_SERVICE_TEST=1 and ROOTCELLAR_APP if you want that")
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	i := &installation{world: &world{t: t}, download: os.Getenv("ROOTCELLAR_APP"), folder: filepath.Join(programs, "Rootcellar")}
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

	t.Cleanup(func() {
		// The context of the test has ended.
		if err := service.New().Uninstall(context.Background()); err != nil {
			t.Error(err)
		}
		if err := os.RemoveAll(i.folder); err != nil {
			t.Error(err)
		}
	})
	return i
}

// onlyForAdministrators makes a folder that only administrators can change, also by moving
// one that it is in.
func onlyForAdministrators(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(os.Getenv("SystemDrive")+`\`, "rootcellar service test ")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	for _, args := range [][]string{
		{"/setowner", "*S-1-5-32-544"}, {"/inheritance:r", "/grant", "*S-1-5-18:(OI)(CI)F", "/grant", "*S-1-5-32-544:(OI)(CI)F"},
	} {
		if out, err := exec.Command("icacls", append([]string{dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	return dir
}

// exFAT returns the top of a new disk with exFAT, which every person can use.
func exFAT(t *testing.T) string {
	t.Helper()
	letter := ""
	for l := 'Z'; l > 'D' && letter == ""; l-- {
		if _, err := os.Stat(string(l) + `:\`); err != nil {
			letter = string(l)
		}
	}
	// By its long name, as diskpart does not find the disk again by a short one.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	disk := filepath.Join(dir, "disk.vhdx")
	diskpart := func(lines ...string) error {
		script := filepath.Join(dir, "script.txt")
		if err := os.WriteFile(script, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o600); err != nil {
			return err
		}
		out, err := exec.Command("diskpart", "/s", script).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	t.Cleanup(func() {
		if err := diskpart(`select vdisk file="`+disk+`"`, "detach vdisk"); err != nil {
			t.Error(err)
		}
	})
	if err := diskpart(`create vdisk file="`+disk+`" maximum=2048 type=expandable`, `select vdisk file="`+disk+`"`, "attach vdisk",
		"create partition primary", "format fs=exfat quick", "assign letter="+letter); err != nil {
		t.Fatal(err)
	}
	return letter + `:\`
}

// newInstallation makes a setup in the home folder of the one who runs the test, with the
// program in this test.
func newInstallation(t *testing.T) *installation {
	return newInstallationTo(t, onlyForAdministrators(t))
}

// newInstallationTo is newInstallation with the backups in the folder disk, or in the home
// folder if that is "".
func newInstallationTo(t *testing.T, disk string) *installation {
	i := newComputer(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(home, "rootcellar service test ")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := service.New().Uninstall(context.Background()); err != nil { // which uses the folder
			t.Error(err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	i.world = &world{t: t, dir: dir, data: datadir.Dir(filepath.Join(dir, "data & more")), docs: filepath.Join(dir, "My docs")}
	if err := os.Mkdir(i.docs, 0o700); err != nil {
		t.Fatal(err)
	}
	if i.disk = disk; disk == "" {
		i.disk = dir
	}
	// ~ is right only if SYSTEM reads it as the home folder of this person.
	below := "~/" + filepath.Base(dir)
	i.configure("target: '" + filepath.Join(i.disk, "backup") + "'\nfolders: [{path: '" + below + "/My docs'}]\nthreads: 1\n")
	i.write(filepath.Join(i.docs, "note.txt"), "a note")

	screen := &terminal{w: i.world}
	p := command.New()
	p.In, p.Out, p.Err = screen, screen, screen
	if code := p.Main(t.Context(), []string{"setup", "--data-dir", string(i.data)}); code != 0 {
		t.Fatalf("setup: exit code %d:\n%s", code, recoveryCode.ReplaceAllString(screen.String(), "***"))
	}
	if disk != "" { // what this test has made in it may belong to the one who runs it
		if err := datadir.OnlyAdministrators(disk); err != nil {
			t.Fatal(err)
		}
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

// shutdownLimit returns how long Windows waits for the service when the computer is turned off.
func (i *installation) shutdownLimit() time.Duration {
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
	var limit, needed uint32
	if err := windows.QueryServiceConfig2(s.Handle, windows.SERVICE_CONFIG_PRESHUTDOWN_INFO, (*byte)(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit)), &needed); err != nil {
		i.t.Fatal(err)
	}
	return time.Duration(limit) * time.Millisecond
}

func (i *installation) install(program string) string {
	i.t.Helper()
	return i.say(program, 0, words("install"), "now runs in the background, also after a restart", i.docs, "any file on this computer", "\n  "+i.program+"\n")
}

func (i *installation) wantRunning() {
	i.t.Helper()
	i.say(i.program, 0, words("status"), "Rootcellar runs in the background.")
	wantSameVersion(i.t, i.data, i.program)
}

// The service makes a backup from a shadow copy that nobody asked for, and does what the
// person asks for.
func TestServiceInstall(t *testing.T) {
	pathBefore, kindBefore := computerPath(t)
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
	i.programs() // restic is there
	if got := i.shutdownLimit(); got != time.Minute {
		t.Errorf("Windows gives it %v when the computer is turned off", got)
	}

	// The command that install shows works in a new window with PowerShell.
	path, kind := computerPath(t)
	if path != pathBefore+";"+i.folder || kind != kindBefore {
		t.Errorf("the PATH of type %d became %q of type %d, from %q", kindBefore, path, kind, pathBefore)
	}
	path, err := registry.ExpandString(path)
	if err != nil {
		t.Fatal(err)
	}
	_, shown, _ := strings.Cut(output, "See how it goes with\n\n  ")
	shown, _, _ = strings.Cut(shown, "\n")
	if !strings.HasPrefix(shown, "rootcellar status") {
		t.Errorf("install shows %q", shown)
	}
	window := exec.Command("powershell", "-NoProfile", "-Command", shown+"; exit $LASTEXITCODE")
	window.Env = append(os.Environ(), "Path="+path)
	if b, err := window.CombinedOutput(); err != nil || !strings.Contains(string(b), "Rootcellar runs in the background.") {
		t.Errorf("PowerShell does not know %q: %v\n%s", shown, err, b)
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
	if path, kind := computerPath(t); path != pathBefore || kind != kindBefore {
		t.Errorf("the PATH is %q of type %d after uninstall, want %q of type %d", path, kind, pathBefore, kindBefore)
	}
	i.say(i.download, 0, words("status"), `Start it with "rootcellar run"`)
}

// computerPath returns the PATH of all users as it is written, and its type.
func computerPath(t *testing.T) (value string, kind uint32) {
	t.Helper()
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, registry.QUERY_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	if value, kind, err = key.GetStringValue("Path"); err != nil {
		t.Fatal(err)
	}
	return value, kind
}

// A person could make the service delete other files with a link in a folder of their own.
func TestServiceRefusesATargetOfThePerson(t *testing.T) {
	i := newInstallationTo(t, "")
	i.say(i.download, 1, words("install"), filepath.Join(i.disk, "backup"), "SFTP", "rootcellar run", "Nothing was changed")
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Errorf("after install: %+v, %v", status, err)
	}
	if _, err := os.Stat(i.folder); !os.IsNotExist(err) {
		t.Errorf("the folder for the program was made: %v", err)
	}
	i.say(i.download, 0, words("backup"), "was backed up") // with only the rights of the person
}

// The person can stop the service, put a link in place of the data folder, and start it.
func TestServiceRefusesALinkAsDataFolder(t *testing.T) {
	i := newInstallation(t)
	i.install(i.download)
	i.waitUntil("a backup", 3*time.Minute, func() bool { return i.done() == 1 })
	i.say(i.program, 0, words("stop"), "is stopped")
	data, moved, other := string(i.data), string(i.data)+" moved", filepath.Join(i.dir, "other")
	if err := os.Rename(data, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(other, os.DirFS(moved)); err != nil {
		t.Fatal(err)
	}
	theirs := datadir.Dir(other)
	for _, path := range []string{theirs.Log(), filepath.Join(other, "lock")} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", data, other).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	i.say(i.program, 0, words("start"), "is started")
	log := datadir.Dir(i.folder).Log()
	i.waitUntil("it refuses the folder", time.Minute, func() bool {
		b, _ := os.ReadFile(log)
		return strings.Contains(string(b), "does not use the data folder")
	})
	i.say(i.program, 0, words("status"), "does not back up yet", log)
	for _, path := range []string{theirs.Log(), filepath.Join(other, "lock")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s was made: %v", path, err)
		}
	}
	i.say(i.program, 0, words("stop"), "is stopped")

	if err := os.Remove(data); err != nil { // the link
		t.Fatal(err)
	}
	if err := os.Rename(moved, data); err != nil {
		t.Fatal(err)
	}
	i.say(i.program, 0, words("start"), "is started")
	i.waitUntil("the start", time.Minute, i.running)
	i.wantRunning()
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
	i.waitUntil("the start", time.Minute, i.running)
	i.wantRunning()
	second := i.pid()
	if second == first {
		t.Errorf("process %d again", first)
	}
	i.say(i.program, 0, words("restart"), "is started again")
	i.waitUntil("the restart", time.Minute, i.running)
	i.wantRunning()
	if third := i.pid(); third == second {
		t.Errorf("process %d again after restart", third)
	} else {
		second = third
	}

	// Install again while it runs.
	before, err := os.Stat(i.program)
	if err != nil {
		t.Fatal(err)
	}
	i.install(i.download)
	if after, err := os.Stat(i.program); err != nil || !after.ModTime().After(before.ModTime()) {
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
	i.waitUntil("Windows starts it again", 90*time.Second, i.running)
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

// A person who is not an administrator makes the setup, with the commands of the README and
// in the usual data folder. An administrator installs it.
func TestServiceBacksUpOpenFiles(t *testing.T) {
	i := newComputer(t)
	var err error
	if i.data, err = datadir.Default(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(string(i.data)); err == nil {
		t.Fatalf("there is a setup on this computer, which the test would change: %s", i.data)
	}
	t.Cleanup(func() {
		if err := service.New().Uninstall(context.Background()); err != nil { // which uses the folder
			t.Error(err)
		}
		if err := os.RemoveAll(string(i.data)); err != nil {
			t.Error(err)
		}
	})
	p := newPerson(t, i.download)
	i.docs = p.home
	p.types(1, `.\rootcellar.exe setup`, "an example was written to", i.data.Config())
	target := exFAT(t) + "backup" // which has no links, and lets the person restore
	said := p.act(0, "setup", "target: '"+target+"'\nfolders: [{path: '~'}]\n")
	if !strings.Contains(said, `& "`+p.tests+`" install`) || !strings.Contains(said, `"Run as administrator"`) {
		t.Errorf("setup does not tell how to go on:\n%s", said)
	}
	p.types(1, `.\rootcellar.exe install`, `"Run as administrator"`, "Nothing was changed")

	letter := filepath.Join(p.home, "letter.txt")
	holder := p.start(p.tests, "person-hold", letter, "dear me")
	t.Cleanup(holder.kill)
	i.waitUntil("a program holds the letter open", time.Minute, func() bool { return strings.Contains(holder.output.String(), "it is open") })
	if b, err := os.ReadFile(letter); err == nil {
		t.Fatalf("others can read the open file: %q", b)
	}

	i.install(filepath.Join(p.folder, "rootcellar.exe"))
	i.waitUntil("a backup", 3*time.Minute, func() bool { return i.done() == 1 })
	if f := i.state().Folders[p.home]; !f.Shadowed || f.NoSnapshot != "" {
		i.fatalf("not from a shadow copy: %+v", f)
	}

	installed := `& "` + i.program + `" `
	status := p.types(0, "rootcellar status", "Rootcellar runs in the background.", "\n"+p.home+"\n  Last backup: ")
	if strings.Contains(status, p.home+"\n  Last backup: never") || strings.Contains(status, "letter.txt") {
		t.Errorf("status said:\n%s", status)
	}
	p.types(0, installed+`restore latest ~/letter.txt --to ~/restored`, "letter.txt")
	i.wantFile(filepath.Join(p.home, "restored", "letter.txt"), "dear me")
	// Windows keeps the settings of a person who is logged in locked.
	p.types(0, installed+`restore latest ~/NTUSER.DAT --to ~/settings`, "NTUSER.DAT")
	if b, err := os.ReadFile(filepath.Join(p.home, "settings", "NTUSER.DAT")); err != nil || !strings.HasPrefix(string(b), "regf") {
		t.Errorf("NTUSER.DAT has %d bytes and is not what Windows makes, %v", len(b), err)
	}

	p.types(0, installed+"backup", "has been asked to do it")
	i.waitUntil("the backup that was asked for", 3*time.Minute, func() bool { return i.done() == 2 })
	if n := len(shortID.FindAllString(p.types(0, installed+"snapshots ~"), -1)); n != 2 {
		t.Errorf("%d snapshots", n)
	}

	p.types(0, installed+"stop", "is stopped")
	if i.pid() != 0 {
		i.fatalf("it runs after stop")
	}
	p.types(0, installed+"status", "is installed, but stopped")
	p.types(0, installed+"start", "is started")
	i.waitUntil("the start", time.Minute, i.running)
	p.types(0, installed+"restart", "is started again")
	i.waitUntil("the restart", time.Minute, i.running)
	p.types(1, installed+"uninstall", `"Run as administrator"`)

	// What runs as SYSTEM can only be changed by administrators, by the access lists and
	// when the person tries.
	if err := datadir.OnlyAdministrators(i.folder); err != nil {
		t.Error(err)
	}
	p.act(0, append([]string{"break", i.folder, i.folder}, i.programs()...)...)

	i.say(i.download, 0, words("uninstall"), string(i.data))
	p.types(0, `.\rootcellar.exe status`, `Start it with "rootcellar run"`)
	p.types(0, `.\rootcellar.exe restore latest ~/letter.txt --to ~/after`, "letter.txt")
	i.wantFile(filepath.Join(p.home, "after", "letter.txt"), "dear me")
}

// programs returns the installed programs.
func (i *installation) programs() []string {
	i.t.Helper()
	found, err := filepath.Glob(filepath.Join(i.folder, "restic", "restic-*.exe"))
	if err != nil || len(found) != 1 {
		i.t.Fatalf("restic is in %q, %v", found, err)
	}
	return append(found, i.program)
}

// running tells whether the service has opened the backups.
func (i *installation) running() bool {
	holder, held := i.data.Holder()
	return held && holder.Command == "run" && holder.Repository == datadir.RepositoryOpened
}

// sent counts the files with data at the target. restic makes the first of them after it
// has made the shadow copy.
func (i *installation) sent() int {
	found, _ := filepath.Glob(filepath.Join(i.disk, "backup", "data", "*", "*"))
	return len(found)
}

// locks counts the files at the target that say that a restic works there.
func (i *installation) locks() int {
	found, _ := filepath.Glob(filepath.Join(i.disk, "backup", "locks", "*"))
	return len(found)
}

var shadowID = regexp.MustCompile(`(?i)Shadow Copy ID: (\{[0-9a-f-]{36}\})`)

// shadowCopies returns the IDs of all shadow copies on this computer.
func shadowCopies(t *testing.T) []string {
	t.Helper()
	b, err := exec.Command("vssadmin", "list", "shadows").CombinedOutput()
	if !strings.Contains(string(b), "vssadmin") { // the first line of all that it says
		t.Fatalf("vssadmin does not work: %v", err)
	}
	var ids []string
	for _, found := range shadowID.FindAllStringSubmatch(string(b), -1) {
		ids = append(ids, found[1])
	}
	return ids
}

func otherThan(before, now []string) []string {
	return slices.DeleteFunc(now, func(id string) bool { return slices.Contains(before, id) })
}

// The service stops in time while it makes a shadow copy and while it reads from one, and
// leaves none behind.
func TestServiceStopDuringBackup(t *testing.T) {
	before := shadowCopies(t)
	i := newInstallation(t)
	i.writeRandom(filepath.Join(i.docs, "large"), largeBackup)
	newOnes := func() []string { return otherThan(before, shadowCopies(t)) }
	stop := func(during string) {
		t.Helper()
		begin := time.Now()
		i.say(i.program, 0, words("stop"), "is stopped")
		if took := time.Since(begin); took > 20*time.Second {
			t.Errorf("stop %s took %s", during, took)
		}
		if i.pid() != 0 || i.done() != 0 {
			i.fatalf("it did not stop %s", during)
		}
		if n := len(newOnes()); n != 0 {
			t.Errorf("%d shadow copies are left after a stop %s", n, during)
		}
		if n := i.locks(); n != 0 {
			t.Errorf("%d locks are left after a stop %s", n, during)
		}
	}

	i.install(i.download)
	i.waitUntil("the backup begins", time.Minute, func() bool {
		return strings.Contains(i.say(i.program, 0, words("status")), "A backup is running since")
	})
	if i.sent() > 0 {
		i.fatalf("the shadow copy was made already")
	}
	stop("before the shadow copy was made")

	i.say(i.program, 0, words("start"), "is started")
	i.waitUntil("the backup sends data", 2*time.Minute, func() bool { return i.sent() > 0 })
	if n := len(newOnes()); n != 1 {
		t.Errorf("%d shadow copies during the backup, want 1", n)
	}
	stop("during the backup")

	i.say(i.program, 0, words("start"), "is started")
	i.waitUntil("the backup after it", 5*time.Minute, func() bool { return i.done() == 1 })
	if f := i.state().Folders[i.docs]; !f.Shadowed {
		t.Errorf("not from a shadow copy: %+v", f)
	}
	if n := len(newOnes()); n != 0 {
		t.Errorf("%d shadow copies are left", n)
	}
}

func TestServiceInstallAgain(t *testing.T) {
	before := shadowCopies(t)
	i := newInstallation(t)
	i.writeRandom(filepath.Join(i.docs, "large"), largeBackup)
	i.install(i.download)
	old := i.pid()
	i.waitUntil("the backup sends data", 2*time.Minute, func() bool { return i.sent() > 0 })

	// A program works with something after its end, and is then another one.
	newer := filepath.Join(i.dir, "newer.exe")
	b, err := os.ReadFile(i.download)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, "newer"...)
	if err := os.WriteFile(newer, b, 0o600); err != nil {
		t.Fatal(err)
	}
	i.install(newer)
	stopped := strings.Index(i.log(), " stopped\n")
	if finished := strings.Index(i.log(), " was backed up: "); stopped < 0 || finished >= 0 && finished < stopped {
		i.fatalf("the backup did not run when it was stopped")
	}
	if got, err := os.ReadFile(i.program); err != nil || !bytes.Equal(got, b) {
		t.Errorf("the program was not replaced: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(i.folder, ".rootcellar-*")); len(left) > 0 {
		t.Errorf("the old program is left in %q", left)
	}
	if i.pid() == old {
		t.Error("the old program still runs")
	}
	i.waitUntil("the backup after it", 5*time.Minute, func() bool { return i.done() == 1 })
	if left := otherThan(before, shadowCopies(t)); len(left) != 0 {
		t.Errorf("%d shadow copies are left", len(left))
	}

	i.say(newer, 0, words("uninstall"), string(i.data))
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Errorf("after uninstall: %+v, %v", status, err)
	}
	if _, err := os.Stat(i.folder); !os.IsNotExist(err) {
		t.Errorf("the program is left: %v", err)
	}
	if n := len(shortID.FindAllString(i.say(newer, 0, []string{"snapshots", i.docs}), -1)); n != 1 { // which needs the data folder
		t.Errorf("%d snapshots after uninstall", n)
	}
}
