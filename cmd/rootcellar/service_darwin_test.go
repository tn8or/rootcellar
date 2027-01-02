// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// installation is a Rootcellar.app that runs in the background of this Mac.
type installation struct {
	*world
	app       string // the one to install from, in ROOTCELLAR_APP
	installed string
	target    string // of launchctl
}

// newInstallation makes a setup in the home folder, with the program in this test. It
// refuses if the Mac has a Rootcellar, as there can only be one.
func newInstallation(t *testing.T) *installation {
	if os.Getenv("ROOTCELLAR_SERVICE_TEST") != "1" {
		t.Skip("it installs a background job. Set ROOTCELLAR_SERVICE_TEST=1 and ROOTCELLAR_APP if you want that")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	i := &installation{app: os.Getenv("ROOTCELLAR_APP"), target: "gui/" + strconv.Itoa(os.Getuid()) + "/dk.rootcellar.agent"}
	if _, err := os.Stat(i.program(i.app)); err != nil {
		t.Fatalf("ROOTCELLAR_APP must be a Rootcellar.app: %v", err)
	}
	job := filepath.Join(home, "Library", "LaunchAgents", "dk.rootcellar.agent.plist")
	apps := []string{"/Applications/Rootcellar.app", filepath.Join(home, "Applications", "Rootcellar.app")}
	for _, path := range append([]string{job}, apps...) {
		if _, err := os.Lstat(path); err == nil {
			t.Fatalf("Rootcellar is installed on this Mac, and the test would replace it: %s", path)
		}
	}
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Fatalf("Rootcellar runs in the background on this Mac: %+v, %v", status, err)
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
		for _, path := range append([]string{dir}, apps...) {
			if err := os.RemoveAll(path); err != nil {
				t.Error(err)
			}
		}
	})
	i.world = &world{t: t, dir: dir, data: datadir.Dir(filepath.Join(dir, "data & <more>")), docs: filepath.Join(dir, "My docs")}
	for _, d := range []string{i.docs, filepath.Join(dir, "disk")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// ~ is right only if launchd gives the job the home folder.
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

func (i *installation) program(app string) string {
	return filepath.Join(app, "Contents", "MacOS", "rootcellar")
}

// say runs the program in app, and returns what it says.
func (i *installation) say(app string, code int, args []string, texts ...string) string {
	i.t.Helper()
	ctx, cancel := context.WithTimeout(i.t.Context(), 3*time.Minute)
	defer cancel()
	begin := time.Now()
	cmd := exec.CommandContext(ctx, i.program(app), append([]string{"--data-dir", string(i.data)}, args...)...)
	b, err := cmd.CombinedOutput()
	if args[0] != "status" { // which is quick, and asked often
		i.t.Logf("%q took %s", args, time.Since(begin).Round(100*time.Millisecond))
	}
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
	// Not all that launchd says, as the logs of CI are public.
	i.t.Fatalf("launchd says:\n%s\nThe log:\n%s", strings.Join(jobLines.FindAllString(i.launchd(), -1), "\n"), i.log())
}

// launchd returns what launchd says about the job.
func (i *installation) launchd() string {
	b, _ := exec.Command("/bin/launchctl", "print", i.target).CombinedOutput()
	return string(b)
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

var jobLines = regexp.MustCompile(`(?m)^\t(state|pid|last exit code) = .*$`)

var pidLine = regexp.MustCompile(`(?m)^\tpid = ([0-9]+)$`)

// pid returns the process of the job, or 0.
func (i *installation) pid() int {
	if found := pidLine.FindStringSubmatch(i.launchd()); found != nil {
		pid, _ := strconv.Atoi(found[1])
		return pid
	}
	return 0
}

// wantRunning fails if the job is not the installed program, and returns its process.
func (i *installation) wantRunning() int {
	i.t.Helper()
	i.say(i.installed, 0, words("status"), "Rootcellar runs in the background.")
	pid := i.pid()
	b, err := exec.Command("/bin/ps", "-ww", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if want := i.program(i.installed) + " run --data-dir " + string(i.data); err != nil || strings.TrimSpace(string(b)) != want {
		i.fatalf("process %d is %q, %v, want %q", pid, b, err, want)
	}
	wantSameVersion(i.t, i.data, i.program(i.installed))
	return pid
}

func (i *installation) install(app string) {
	i.t.Helper()
	output := i.say(app, 0, words("install"), "now runs in the background, also after a restart, when you log in", i.docs)
	for _, folder := range []string{"/Applications", filepath.Join(filepath.Dir(i.dir), "Applications")} {
		if at := filepath.Join(folder, "Rootcellar.app"); strings.Contains(output, "\n  "+i.program(at)+"\n") {
			i.installed = at
			return
		}
	}
	i.fatalf("install does not say where:\n%s", output)
}

// done counts the backups in the log that ended well.
func (i *installation) done() int { return strings.Count(i.log(), " was backed up: ") }

func (i *installation) snapshots() int {
	i.t.Helper()
	return len(shortID.FindAllString(i.say(i.installed, 0, []string{"snapshots", i.docs}), -1))
}

func (i *installation) installedApp() os.FileInfo {
	i.t.Helper()
	info, err := os.Stat(i.installed)
	if err != nil {
		i.t.Fatal(err)
	}
	return info
}

// The app can be installed, and then makes a backup that nobody asked for. This is also
// run with the app that Apple has notarized, marked as downloaded.
func TestServiceInstall(t *testing.T) {
	i := newInstallation(t)
	i.install(i.app)
	i.wantRunning()
	i.waitUntil("a backup", 2*time.Minute, func() bool { return i.done() > 0 })
	if n := i.snapshots(); n != 1 {
		t.Errorf("%d snapshots", n)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--strict", "--deep", i.installed).CombinedOutput(); err != nil {
		t.Errorf("the signature of the copy: %v\n%s", err, out)
	}

	i.say(i.installed, 0, words("uninstall"), string(i.data), "\n  "+i.installed+"\n")
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Errorf("after uninstall: %+v, %v", status, err)
	}
	if n := i.snapshots(); n != 1 { // which needs the data folder
		t.Errorf("%d snapshots after uninstall", n)
	}
	i.say(i.installed, 0, words("status"), `Start it with "rootcellar run"`)
}

// windowPID returns the process of the window of the installed app, or 0.
func (i *installation) windowPID() int {
	b, _ := exec.Command("/usr/bin/pgrep", "-f", "^"+regexp.QuoteMeta(i.program(i.installed)+"-app")).Output()
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b))) // 0 if there are two
	return pid
}

// What macOS calls an app with and without an icon in the Dock. This one has it while its
// window is open.
const (
	inDock  = "Foreground"
	notDock = "UIElement"
)

// appType returns what macOS calls the app of a process, or "".
func (i *installation) appType(pid int) string {
	b, _ := exec.Command("/usr/bin/lsappinfo", "list").Output()
	found := regexp.MustCompile(`\bpid = ` + strconv.Itoa(pid) + `\s+type="([^"]*)"`).FindSubmatch(b)
	if found == nil {
		return ""
	}
	return string(found[1])
}

// An update does not disturb the window that is open. When the window is hidden, the new app
// takes over. Both are opened as a person does, while the job from the same app runs.
func TestServiceInstallWhileOpen(t *testing.T) {
	i := newInstallation(t)
	i.install(i.app)
	before := i.installedApp()
	t.Cleanup(func() {
		if pid := i.windowPID(); pid != 0 {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	open := func(args ...string) int {
		t.Helper()
		i.wantRunning()
		if out, err := exec.Command("/usr/bin/open", append([]string{"-g", i.installed}, args...)...).CombinedOutput(); err != nil {
			i.fatalf("open: %v\n%s", err, out)
		}
		i.waitUntil("the app opens", 20*time.Second, func() bool { return i.windowPID() != 0 })
		return i.windowPID()
	}

	shown := open()
	for begin := time.Now(); i.appType(shown) != inDock; time.Sleep(200 * time.Millisecond) {
		if time.Since(begin) > 20*time.Second {
			i.fatalf("the window is not shown: process %d of %d has the type %q", shown, i.windowPID(), i.appType(shown))
		}
	}
	i.install(i.app)
	if os.SameFile(before, i.installedApp()) {
		t.Error("the app was not replaced")
	}
	i.wantRunning()
	time.Sleep(15 * time.Second) // longer than the app takes to notice
	if pid := i.windowPID(); pid != shown || i.appType(shown) != inDock {
		i.fatalf("the open window did not stay: process %d became %d, with the type %q", shown, pid, i.appType(pid))
	}
	kill := func(pid int) {
		t.Helper()
		if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		i.waitUntil("the app ends", 10*time.Second, func() bool { return i.windowPID() == 0 })
	}
	kill(shown)

	hidden := open("--args", "--hidden")
	time.Sleep(8 * time.Second) // longer than it waits for its page
	if kind := i.appType(hidden); kind != notDock {
		t.Errorf("the window should be hidden, and the app has the type %q", kind)
	}
	i.install(i.app)
	i.waitUntil("the new app takes over", 40*time.Second, func() bool {
		pid := i.windowPID()
		return pid != 0 && pid != hidden
	})
	renewed := i.windowPID()
	time.Sleep(8 * time.Second)
	if pid, kind := i.windowPID(), i.appType(renewed); pid != renewed || kind != notDock {
		t.Errorf("the new app did not stay hidden: process %d became %d, with the type %q", renewed, pid, kind)
	}
	i.wantRunning()
	kill(renewed)

	result := filepath.Join(i.dir, "self-test.json")
	out, err := exec.Command(i.program(i.installed)+"-app", "--self-test", result).CombinedOutput()
	b, _ := os.ReadFile(result)
	if want := `{"window":true,"tray":true,"bridge":true}`; err != nil || strings.TrimSpace(string(b)) != want {
		t.Errorf("the new app: %v, %s\n%s", err, b, out)
	}
}

func TestServiceControl(t *testing.T) {
	i := newInstallation(t)
	i.install(i.app)
	first := i.wantRunning()
	i.waitUntil("a backup", 2*time.Minute, func() bool { return i.done() > 0 })

	// With sudo, launchd knows nothing about the job, which must not look as if it is gone.
	for command, code := range map[string]int{"status": 0, "stop": 1, "uninstall": 1} {
		cmd := exec.Command("/usr/bin/sudo", "-n", i.program(i.installed), "--data-dir", string(i.data), command)
		b, _ := cmd.CombinedOutput()
		if got := cmd.ProcessState.ExitCode(); got != code || !strings.Contains(string(b), "without sudo") {
			i.fatalf("%s with sudo: exit code %d, want %d:\n%s", command, got, code, b)
		}
	}
	if pid := i.wantRunning(); pid != first {
		t.Errorf("process %d became %d", first, pid)
	}

	i.say(i.installed, 0, words("stop"), "is stopped")
	if _, held := i.data.Holder(); held || syscall.Kill(first, 0) == nil {
		i.fatalf("it runs after stop")
	}
	i.say(i.installed, 0, words("status"), "is installed, but stopped")
	i.say(i.installed, 0, words("stop"), "is stopped")

	// As when it is turned off in System Settings.
	if out, err := exec.Command("/bin/launchctl", "disable", i.target).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	enable := func() {
		if out, err := exec.Command("/bin/launchctl", "enable", i.target).CombinedOutput(); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	}
	defer enable()
	i.say(i.installed, 1, words("start"), "System Settings, General, Login Items")
	enable()

	i.say(i.installed, 0, words("start"), "is started")
	running := func() bool {
		holder, held := i.data.Holder()
		return held && holder.Command == "run" && holder.Repository == datadir.RepositoryOpened
	}
	i.waitUntil("the start", 30*time.Second, running)
	started := i.wantRunning()
	i.say(i.installed, 0, words("restart"), "is started again")
	i.waitUntil("the restart", 30*time.Second, running)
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
	i.waitUntil("launchd starts it again", 90*time.Second, running)
	t.Logf("launchd started it again after %s", time.Since(begin).Round(time.Second))
	if third := i.wantRunning(); third == second {
		t.Errorf("process %d again", third)
	}
}

func TestServiceInstallAgain(t *testing.T) {
	i := newInstallation(t)
	i.writeRandom(filepath.Join(i.docs, "large"), largeBackup)
	i.install(i.app)
	before, old := i.installedApp(), i.pid()
	i.waitUntil("the large backup", 2*time.Minute, func() bool {
		return strings.Contains(i.say(i.installed, 0, words("status")), "A backup is running since")
	})
	i.install(i.app)
	stopped := strings.Index(i.log(), " stopped\n")
	if finished := strings.Index(i.log(), " was backed up: "); stopped < 0 || finished >= 0 && finished < stopped {
		i.fatalf("the backup did not run when it was stopped")
	}
	if os.SameFile(before, i.installedApp()) {
		t.Error("the app was not replaced")
	}
	if i.wantRunning() == old {
		t.Error("the old program still runs")
	}
	i.waitUntil("the large backup is done", 5*time.Minute, func() bool { return i.done() > 0 })

	// From the installed copy, the job starts again, and the app stays.
	before, old = i.installedApp(), i.pid()
	i.install(i.installed)
	if !os.SameFile(before, i.installedApp()) {
		t.Error("the app was replaced with itself")
	}
	if i.wantRunning() == old {
		t.Error("the job was not started again")
	}
}
