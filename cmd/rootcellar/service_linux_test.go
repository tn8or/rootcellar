// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/command"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
)

// largeBackup is long enough to be stopped halfway.
const largeBackup = 3 << 30

// packaged is where the .deb has the program.
const packaged = "/usr/bin/rootcellar"

// installation is a Rootcellar that runs in the background of this computer, as a job of the
// user who runs the test, or of the system if that is root.
type installation struct {
	*world
	program   string // the one to install from, in ROOTCELLAR_APP
	installed string
}

// newInstallation makes a setup in the home folder, with the program in this test. It
// refuses if the user has a Rootcellar, as there can only be one.
func newInstallation(t *testing.T) *installation {
	if os.Getenv("ROOTCELLAR_SERVICE_TEST") != "1" {
		t.Skip("it installs a background job. Set ROOTCELLAR_SERVICE_TEST=1 and ROOTCELLAR_APP if you want that")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	i := &installation{program: os.Getenv("ROOTCELLAR_APP")}
	if _, err := os.Stat(i.program); err != nil {
		t.Fatalf("ROOTCELLAR_APP must be the program: %v", err)
	}
	copied := filepath.Join(home, ".local", "bin", "rootcellar")
	if os.Getuid() == 0 {
		copied = "/usr/local/bin/rootcellar"
	}
	if _, err := os.Lstat(copied); err == nil {
		t.Fatalf("Rootcellar is installed here, and the test would replace it: %s", copied)
	}
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Fatalf("Rootcellar runs in the background here: %+v, %v", status, err)
	}
	i.installed = copied
	if i.program == packaged {
		i.installed = packaged
	}

	dir, err := os.MkdirTemp(home, "rootcellar-service-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The context of the test has ended.
		if err := service.New().Uninstall(context.Background()); err != nil {
			t.Error(err)
		}
		for _, path := range []string{dir, copied} {
			if err := os.RemoveAll(path); err != nil {
				t.Error(err)
			}
		}
	})
	// The names have what means something in a unit.
	i.world = &world{t: t, dir: dir, data: datadir.Dir(filepath.Join(dir, `data 100% $HOME "x"`)), docs: filepath.Join(dir, "My docs")}
	for _, d := range []string{i.docs, filepath.Join(dir, "disk")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	below := "~/" + filepath.Base(dir)
	i.configure("target: '" + below + "/disk/backup'\nfolders: [{path: '" + below + "/My docs'}]\nthreads: 1\n")
	i.write(filepath.Join(i.docs, "note.txt"), "a note")

	screen := &terminal{w: i.world}
	p := command.New()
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
	cmd := exec.CommandContext(ctx, program, append([]string{"--data-dir", string(i.data)}, args...)...)
	b, err := cmd.CombinedOutput()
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

// fatalf also tells how the job is, and what its log says.
func (i *installation) fatalf(format string, args ...any) {
	i.t.Helper()
	i.t.Errorf(format, args...)
	i.t.Fatalf("systemd says:\n%s\nThe log:\n%s", i.systemctl("show", "--property=ActiveState,SubState,Result,ExecMainStatus,NRestarts", "rootcellar.service"), i.log())
}

func (i *installation) systemctl(args ...string) string {
	if os.Getuid() != 0 {
		args = append([]string{"--user"}, args...)
	}
	cmd := exec.Command("systemctl", args...)
	cmd.Env = append(os.Environ(), "XDG_RUNTIME_DIR=/run/user/"+strconv.Itoa(os.Getuid()))
	b, _ := cmd.CombinedOutput()
	return strings.TrimSpace(string(b))
}

func (i *installation) log() string {
	b, _ := os.ReadFile(i.data.Log())
	return string(b)
}

func (i *installation) waitUntil(what string, limit time.Duration, done func() bool) {
	i.t.Helper()
	for begin := time.Now(); !done(); time.Sleep(200 * time.Millisecond) {
		if time.Since(begin) > limit {
			i.fatalf("it never happened: %s", what)
		}
	}
}

// pid returns the process of the job, or 0.
func (i *installation) pid() int {
	pid, _ := strconv.Atoi(i.systemctl("show", "--property=MainPID", "--value", "rootcellar.service"))
	return pid
}

func (i *installation) opened() bool {
	holder, held := i.data.Holder()
	return held && holder.Command == "run" && holder.Hosted && holder.Repository == datadir.RepositoryOpened
}

// wantRunning fails if the job is not the installed program, and returns its process.
func (i *installation) wantRunning() int {
	i.t.Helper()
	i.say(i.installed, 0, words("status"), "Rootcellar runs in the background.")
	pid := i.pid()
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if want := strings.Join([]string{i.installed, "run", "--data-dir", string(i.data), ""}, "\x00"); err != nil || string(b) != want {
		i.fatalf("process %d is %q, %v, want %q", pid, b, err, want)
	}
	return pid
}

func (i *installation) install(program string) {
	i.t.Helper()
	output := i.say(program, 0, words("install"), "now runs in the background, also after a restart", i.docs, "\n  "+i.installed+"\n")
	if strings.Contains(output, "logged in") {
		i.fatalf("it does not run without a login:\n%s", output)
	}
}

// done counts the backups in the log that ended well.
func (i *installation) done() int { return strings.Count(i.log(), " was backed up: ") }

func (i *installation) snapshots() int {
	i.t.Helper()
	return len(shortID.FindAllString(i.say(i.installed, 0, []string{"snapshots", i.docs}), -1))
}

// startLargeBackup installs the job, and returns when it is in the middle of a backup.
func (i *installation) startLargeBackup() {
	i.t.Helper()
	i.writeRandom(filepath.Join(i.docs, "large"), largeBackup)
	i.install(i.program)
	i.waitUntil("the large backup", 2*time.Minute, func() bool {
		return strings.Contains(i.say(i.installed, 0, words("status")), "A backup is running since")
	})
}

// wantStoppedHalfway fails if the large backup was done before it was stopped.
func (i *installation) wantStoppedHalfway() {
	i.t.Helper()
	stopped := strings.Index(i.log(), " stopped\n")
	if finished := strings.Index(i.log(), " was backed up: "); stopped < 0 || finished >= 0 && finished < stopped {
		i.fatalf("the backup did not run when it was stopped")
	}
}

// The program can be installed, and then makes a backup that nobody asked for.
func TestServiceInstall(t *testing.T) {
	i := newInstallation(t)
	i.install(i.program)
	i.wantRunning()
	i.waitUntil("a backup", 2*time.Minute, func() bool { return i.done() > 0 })
	if n := i.snapshots(); n != 1 {
		t.Errorf("%d snapshots", n)
	}
	if got := i.systemctl("is-enabled", "rootcellar.service"); got != "enabled" {
		t.Errorf("the job is %q", got)
	}

	i.say(i.installed, 0, words("uninstall"), string(i.data), "\n  "+i.installed+"\n")
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Errorf("after uninstall: %+v, %v", status, err)
	}
	if got := i.systemctl("show", "--property=LoadState,ActiveState", "rootcellar.service"); got != "LoadState=not-found\nActiveState=inactive" {
		t.Errorf("after uninstall, systemd says %q", got)
	}
	if n := i.snapshots(); n != 1 { // which needs the data folder
		t.Errorf("%d snapshots after uninstall", n)
	}
	i.say(i.installed, 0, words("status"), `Start it with "rootcellar run"`)
}

func TestServiceControl(t *testing.T) {
	i := newInstallation(t)
	i.install(i.program)
	first := i.wantRunning()
	i.say(i.installed, 0, words("stop"), "is stopped")
	if err := syscall.Kill(first, 0); err != syscall.ESRCH {
		t.Errorf("process %d after stop: %v", first, err)
	}
	if got := i.systemctl("show", "--property=ActiveState,Result", "rootcellar.service"); !strings.Contains(got, "ActiveState=inactive") {
		t.Errorf("after stop, systemd says %q", got)
	}
	i.say(i.installed, 0, words("status"), "installed, but stopped")
	i.say(i.installed, 0, words("start"), "is started")
	i.waitUntil("the start", 30*time.Second, i.opened)
	started := i.wantRunning()
	i.say(i.installed, 0, words("restart"), "is started again")
	i.waitUntil("the restart", 30*time.Second, i.opened)
	second := i.wantRunning()
	if second == started {
		t.Errorf("process %d again after restart", second)
	}

	if err := syscall.Kill(second, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	i.waitUntil("the end", 10*time.Second, func() bool { return i.pid() != second })
	i.say(i.installed, 0, words("status"), "has started in the background, but does not back up yet")
	i.waitUntil("systemd starts it again", 90*time.Second, i.opened)
	t.Logf("systemd started it again after %s", time.Since(begin).Round(time.Second))
	if third := i.wantRunning(); third == second {
		t.Errorf("process %d again", third)
	}
}

func TestServiceInstallAgain(t *testing.T) {
	i := newInstallation(t)
	i.startLargeBackup()
	old := i.pid()
	i.install(i.program)
	i.wantStoppedHalfway()
	if i.wantRunning() == old {
		t.Error("the old program still runs")
	}
	i.waitUntil("the large backup is done", 5*time.Minute, func() bool { return i.done() > 0 })
	old = i.pid()
	i.install(i.installed)
	if i.wantRunning() == old {
		t.Error("the job was not started again")
	}
}

// Another version of the package makes the job go on with the new program.
func TestServicePackageUpdate(t *testing.T) {
	deb := os.Getenv("ROOTCELLAR_DEB")
	if deb == "" || os.Getenv("ROOTCELLAR_APP") != packaged {
		t.Skip("ROOTCELLAR_DEB is not the package to update to, with ROOTCELLAR_APP=" + packaged)
	}
	i := newInstallation(t)
	i.startLargeBackup()
	old := i.pid()
	args := words("dpkg --install " + deb)
	if os.Getuid() != 0 {
		args = append(words("sudo -n"), args...)
	}
	if b, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	i.waitUntil("the job starts again", 2*time.Minute, func() bool { return i.pid() != old && i.opened() })
	i.wantStoppedHalfway()
	i.wantRunning()
	i.waitUntil("the large backup is done", 5*time.Minute, func() bool { return i.done() > 0 })
}
