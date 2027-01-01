// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// linuxBox is a Linux computer with systemd, and a downloaded program that is not installed.
type linuxBox struct {
	systemd
	t          *testing.T
	root       string
	downloaded string
	state      string // ActiveState
	busAfter   int    // how many calls fail before the systemd of the user answers
	refuse     string // the command that fails
	lingering  bool
	noLinger   error
	calls      []string
	paused     time.Duration
}

func newLinux(t *testing.T, uid int) *linuxBox {
	if runtime.GOOS == "windows" {
		t.Skip("its files have no permission to run")
	}
	root := t.TempDir()
	l := &linuxBox{t: t, root: root, downloaded: filepath.Join(root, "Downloads", "rootcellar-linux-amd64"), state: "inactive"}
	l.program(l.downloaded, "new")
	home := filepath.Join(root, "home", "anna")
	l.systemd = systemd{
		uid: uid, home: home, root: root, path: filepath.Join(home, ".local", "bin") + ":" + filepath.Join(root, "usr/local/bin"),
		dataDir:    func() (string, error) { return filepath.Join(home, ".config", "Rootcellar"), nil },
		executable: func() (string, error) { return l.downloaded, nil },
		systemctl:  l.play,
		owner:      func(string) (int, error) { return uid, nil },
		lingers:    func() bool { return l.lingering },
		linger: func(context.Context) error {
			l.lingering = l.noLinger == nil
			return l.noLinger
		},
		pause: func(ctx context.Context, d time.Duration) error { l.paused += d; return ctx.Err() },
	}
	l.mkdir("run/systemd/system")
	return l
}

func (l *linuxBox) mkdir(name string) {
	l.t.Helper()
	if err := os.MkdirAll(filepath.Join(l.root, name), 0o700); err != nil {
		l.t.Fatal(err)
	}
}

func (l *linuxBox) program(path, content string) {
	l.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o700)); err != nil {
		l.t.Fatal(err)
	}
}

func (l *linuxBox) wantProgram(path, want string) {
	l.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		l.t.Errorf("%s is %q, %v, want %q", path, b, err, want)
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o100 == 0 {
		l.t.Errorf("%s has mode %v", path, info.Mode())
	}
}

// play is systemctl.
func (l *linuxBox) play(_ context.Context, args ...string) (string, int, error) {
	l.calls = append(l.calls, strings.Join(args, " "))
	if l.busAfter > 0 {
		l.busAfter--
		return "Failed to connect to bus: No such file or directory\n", 1, nil
	}
	if args[0] == l.refuse {
		return "Failed: it is masked.\nSee the manual.\n", 1, nil
	}
	switch args[0] {
	case "show":
		return "ActiveState=" + l.state + "\n", 0, nil
	case "start":
		l.state = "active"
	case "stop":
		l.state = "inactive"
	case "daemon-reload", "enable", "disable":
	default:
		l.t.Errorf("systemctl %q", args)
	}
	return "", 0, nil
}

func TestUnit(t *testing.T) {
	const program, dataDir = `/home/an%na $x/.local/bin/rootcellar`, "/data/100% $HOME \"a\" \\ b\nc"
	unit := string(unitFile(program, dataDir, ""))
	for _, line := range []string{
		`ExecStart="/home/an%%na $x/.local/bin/rootcellar" run --data-dir "/data/100%% $$HOME \"a\" \\ b\nc"`,
		`ConditionFileIsExecutable=/home/an%%na $x/.local/bin/rootcellar`,
		"Environment=ROOTCELLAR_HOSTED=1",
		"Restart=on-failure", "RestartSec=60", "StartLimitIntervalSec=0",
		"KillMode=mixed", "TimeoutStopSec=45", "WantedBy=default.target",
	} {
		if !strings.Contains(unit, "\n"+line+"\n") {
			t.Errorf("no line %s in\n%s", line, unit)
		}
	}
	for _, system := range []string{"network.target", "HOME="} {
		if strings.Contains(strings.ReplaceAll(unit, "$HOME", ""), system) {
			t.Errorf("the unit of a user has %s", system)
		}
	}
	if job, err := jobInUnit([]byte(unit)); err != nil || job != (unitJob{program, dataDir}) {
		t.Errorf("read %+v, %v", job, err)
	}

	unit = string(unitFile("/usr/bin/rootcellar", "", "/root"))
	for _, line := range []string{`ExecStart="/usr/bin/rootcellar" run`, `Environment="HOME=/root"`, "After=network.target", "WantedBy=multi-user.target"} {
		if !strings.Contains(unit, "\n"+line+"\n") {
			t.Errorf("no line %s in\n%s", line, unit)
		}
	}
	if _, err := jobInUnit([]byte("[Service]\nExecStart=/bin/true\n")); err == nil {
		t.Error("a unit that somebody else made was read")
	}
}

func TestInstallSystemd(t *testing.T) {
	for name, tc := range map[string]struct {
		uid           int
		program, unit string
	}{
		"user": {1000, "home/anna/.local/bin/rootcellar", "home/anna/.config/systemd/user/rootcellar.service"},
		"root": {0, "usr/local/bin/rootcellar", "etc/systemd/system/rootcellar.service"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLinux(t, tc.uid)
			if status, err := l.Query(); status != (Status{}) || err != nil || l.calls != nil {
				t.Errorf("before: %+v, %v, after %q", status, err, l.calls)
			}
			if err := l.Check(); err != nil {
				t.Error(err)
			}
			program, unit := filepath.Join(l.root, tc.program), filepath.Join(l.root, tc.unit)
			installed, err := l.Install(t.Context(), Job{DataDir: "/data"})
			if err != nil || installed != (Installed{Program: program}) {
				t.Fatalf("%+v, %v", installed, err)
			}
			l.wantProgram(program, "new")
			wantOnly(t, filepath.Dir(program), "rootcellar")
			home := ""
			if tc.uid == 0 {
				home = l.home
			}
			if b, err := os.ReadFile(unit); err != nil || string(b) != string(unitFile(program, "/data", home)) {
				t.Errorf("%v, the unit is\n%s", err, b)
			}
			if want := []string{"show --property=ActiveState rootcellar.service", "daemon-reload", "enable rootcellar.service"}; !slices.Equal(l.calls, want) {
				t.Errorf("systemctl was called with %q, want %q", l.calls, want)
			}
			if l.lingering != (tc.uid != 0) {
				t.Errorf("lingers: %v", l.lingering)
			}
			want := Status{Installed: true, DataDir: "/data", App: program, Lingers: tc.uid != 0}
			if status, err := l.Query(); status != want || err != nil {
				t.Errorf("installed: %+v, %v", status, err)
			}
			if err := l.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			want.Running = true
			if status, err := l.Query(); status != want || err != nil {
				t.Errorf("started: %+v, %v", status, err)
			}

			// An update stops the job first.
			l.program(l.downloaded, "newer")
			l.calls = nil
			if _, err := l.Install(t.Context(), Job{DataDir: "/data"}); err != nil {
				t.Fatal(err)
			}
			l.wantProgram(program, "newer")
			if !slices.Contains(l.calls, "stop rootcellar.service") || l.state != "inactive" {
				t.Errorf("systemctl was called with %q", l.calls)
			}

			// From the installed program, it stays as it is.
			l.downloaded = program
			if installed, err := l.Install(t.Context(), Job{}); err != nil || installed.Program != program {
				t.Errorf("%+v, %v", installed, err)
			}
			l.wantProgram(program, "newer")

			if err := errors.Join(l.Start(t.Context()), l.Uninstall(t.Context())); err != nil {
				t.Fatal(err)
			}
			if exists(unit) || l.state != "inactive" || !slices.Contains(l.calls, "disable rootcellar.service") {
				t.Errorf("after uninstall, the unit is there: %v, %s, after %q", exists(unit), l.state, l.calls)
			}
			l.wantProgram(program, "newer") // as it can still restore
			if status, err := l.Query(); status != (Status{}) || err != nil {
				t.Errorf("after: %+v, %v", status, err)
			}
			if err := l.Uninstall(t.Context()); err != nil {
				t.Errorf("once more: %v", err)
			}
		})
	}
}

// A package puts the program in /usr/bin and updates it there, so no copy is made.
func TestInstallFromAPackage(t *testing.T) {
	l := newLinux(t, 1000)
	own := filepath.Join(l.root, "home/anna/.local/bin/rootcellar")
	l.program(own, "old")
	l.downloaded = filepath.Join(l.root, "usr/bin/rootcellar")
	l.program(l.downloaded, "packaged")
	l.path = filepath.Join(l.root, "usr/bin")
	installed, err := l.Install(t.Context(), Job{})
	if want := (Installed{Program: l.downloaded, Other: own}); err != nil || installed != want {
		t.Errorf("%+v, %v, want %+v", installed, err, want)
	}
	l.wantProgram(own, "old")
}

func TestInstallTellsAboutThePath(t *testing.T) {
	l := newLinux(t, 1000)
	l.path = "/usr/bin:/bin"
	installed, err := l.Install(t.Context(), Job{})
	if err != nil || installed.NoPath == nil || !strings.Contains(installed.NoPath.Error(), filepath.Dir(installed.Program)) {
		t.Errorf("%+v, %v", installed, err)
	}
}

// XDG_CONFIG_HOME of the shell is not known to systemd, nor to the next shell.
func TestUnitNamesAnUnusualDataFolder(t *testing.T) {
	l := newLinux(t, 1000)
	l.dataDir = func() (string, error) { return "/elsewhere/Rootcellar", nil }
	if _, err := l.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	if status, err := l.Query(); err != nil || status.DataDir != "/elsewhere/Rootcellar" {
		t.Errorf("%+v, %v", status, err)
	}
}

func TestInstallWithoutLingering(t *testing.T) {
	l := newLinux(t, 1000)
	l.noLinger = errors.New("access denied")
	installed, err := l.Install(t.Context(), Job{})
	if err != nil || !errors.Is(installed.OnlyLoggedIn, l.noLinger) {
		t.Errorf("%+v, %v", installed, err)
	}
	if status, err := l.Query(); err != nil || status.Lingers {
		t.Errorf("%+v, %v", status, err)
	}
}

// The systemd of a user who was not logged in takes a moment to start.
func TestInstallWaitsForTheSystemdOfTheUser(t *testing.T) {
	l := newLinux(t, 1000)
	l.busAfter = 3
	if _, err := l.Install(t.Context(), Job{}); err != nil || l.paused == 0 {
		t.Errorf("%v, after %s", err, l.paused)
	}
	l = newLinux(t, 1000)
	l.busAfter = 1000
	if _, err := l.Install(t.Context(), Job{}); err == nil || !strings.Contains(err.Error(), "Log in") {
		t.Errorf("got %v", err)
	}
	if exists(filepath.Join(l.root, "home/anna/.config/systemd/user/rootcellar.service")) {
		t.Error("the unit was written")
	}
}

// Somebody who can change the setup could make a job of root read and change anything.
func TestRootRefusesTheSetupOfAnother(t *testing.T) {
	l := newLinux(t, 0)
	l.owner = func(path string) (int, error) {
		if path != "/home/bo/data" {
			t.Errorf("asked about %s", path)
		}
		return 1001, nil
	}
	if _, err := l.Install(t.Context(), Job{DataDir: "/home/bo/data"}); err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Errorf("got %v", err)
	}
	if exists(filepath.Join(l.root, "usr/local/bin/rootcellar")) || exists(filepath.Join(l.root, "etc/systemd/system/rootcellar.service")) {
		t.Error("something was installed")
	}
}

func TestWithoutSystemd(t *testing.T) {
	l := newLinux(t, 1000)
	if err := os.RemoveAll(filepath.Join(l.root, "run")); err != nil {
		t.Fatal(err)
	}
	if err := l.Check(); err == nil || !strings.Contains(err.Error(), "rootcellar run") {
		t.Errorf("got %v", err)
	}
	if status, err := l.Query(); status != (Status{}) || err != nil {
		t.Errorf("%+v, %v", status, err)
	}
	if err := l.Uninstall(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestSystemdStates(t *testing.T) {
	l := newLinux(t, 1000)
	if _, err := l.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	for state, running := range map[string]bool{
		"active": true, "activating": true, "deactivating": true, "reloading": true, // activating is also between two tries
		"inactive": false, "failed": false,
	} {
		l.state = state
		if status, err := l.Query(); err != nil || status.Running != running {
			t.Errorf("%s: %+v, %v", state, status, err)
		}
	}
}

func TestSystemdRefuses(t *testing.T) {
	l := newLinux(t, 1000)
	l.refuse = "enable"
	if _, err := l.Install(t.Context(), Job{}); err == nil || !strings.Contains(err.Error(), "it is masked") {
		t.Errorf("install: %v", err)
	}
	l.refuse = "start"
	if err := l.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "it is masked") || strings.Contains(err.Error(), "manual") {
		t.Errorf("start: %v", err)
	}
	l.refuse, l.state = "stop", "active"
	if err := l.Stop(t.Context()); err == nil || !strings.Contains(err.Error(), "it is masked") {
		t.Errorf("stop: %v", err)
	}
	if err := l.Uninstall(t.Context()); err == nil {
		t.Error("uninstall left a job that runs")
	}
	l.refuse = "show"
	if _, err := l.Query(); err == nil {
		t.Error("the state was made up")
	}
}
