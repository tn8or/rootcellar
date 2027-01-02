// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/access"
	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

// fakeManager is a background job that notes what is done with it. A started job takes
// the lock as "run" does, unless it is broken.
type fakeManager struct {
	t       *testing.T
	dir     datadir.Dir
	status  service.Status
	broken  bool
	found   string        // what a started job says about the backups; "" for opened
	noShare bool          // a started job says that it cannot open a share
	noMail  bool          // a started job says that it has no password for the mail server
	age     time.Duration // since a started job took the lock; 0 for long
	onQuery func()        // called when the system is asked
	silent  bool          // a started job tells nothing about the backups or its access
	refused int           // how many of the next jobs say that macOS refuses them access
	onNote  func(string)  // called for each thing that is done
	before  string        // the version that Install replaces
	app     string        // that Install has put in place
	reports map[string]string
	ended   error  // of the context that Install got
	other   string // another copy of the app, which Install finds
	copies  service.Copies
	noPath  error            // why the command rootcellar is not known
	fails   map[string]error // by the name of the method, in lower case
	did     []string
	queries int
	version string // that a started job tells; "" for one that is too old to tell
	placed  string // that is told after Install, if not ""
	// stopsAnyway is for a Stop that fails after the job has ended.
	stopsAnyway bool
	job         service.Job
	running     *datadir.Lock
}

func (m *fakeManager) note(what string) error {
	holder, held := m.dir.Holder()
	if held {
		what += " while " + holder.Command + " has the lock"
	}
	m.did = append(m.did, what)
	if m.onNote != nil {
		m.onNote(what)
	}
	name, _, _ := strings.Cut(what, " ")
	return m.fails[name]
}

func (m *fakeManager) Check() error { return m.note("check") }

func (m *fakeManager) Install(ctx context.Context, j service.Job) (service.Installed, error) {
	m.ended = ctx.Err()
	m.job = j
	err := m.note("install")
	if err == nil {
		m.status.Installed, m.status.App = true, cmp.Or(m.app, m.status.App)
		m.version = cmp.Or(m.placed, m.version)
	}
	return service.Installed{Program: "/opt/rootcellar/rootcellar", Version: "0.1.42", Before: m.before, Other: m.other, NoPath: m.noPath}, err
}

func (m *fakeManager) Copies(string) (service.Copies, error) { return m.copies, m.fails["copies"] }

func (m *fakeManager) Report(id, text string) error {
	if m.reports == nil {
		m.reports = map[string]string{}
	}
	err := m.fails["report"]
	if err == nil {
		m.reports[id] = text
	}
	return err
}

func (m *fakeManager) Reported(id string) (string, error) {
	if text, ok := m.reports[id]; ok {
		return text, nil
	}
	return "", errors.New("no such report")
}

func (m *fakeManager) Uninstall(context.Context) error {
	err := m.note("uninstall")
	if err == nil {
		m.status = service.Status{}
	}
	return err
}

func (m *fakeManager) Start(ctx context.Context) error {
	if err := errors.Join(m.note("start"), ctx.Err()); err != nil {
		return err
	}
	m.status.Running = true
	if !m.broken {
		m.takeLock("run"+datadir.Hosted, true)
	}
	return nil
}

func (m *fakeManager) Stop(context.Context) error {
	err := m.note("stop")
	if err == nil || m.stopsAnyway {
		m.status.Running = false
		m.release()
	}
	return err
}

// Query tells about a job for this setup, unless the test says something else.
func (m *fakeManager) Query() (service.Status, error) {
	m.queries++
	if m.onQuery != nil {
		m.onQuery()
	}
	status := m.status
	if status.Installed && status.DataDir == "" {
		status.DataDir = string(m.dir)
	}
	return status, m.fails["query"]
}

// takeLock makes a copy that runs command, with the configuration as it is now or an
// older one.
func (m *fakeManager) takeLock(command string, current bool) {
	m.t.Helper()
	lock, err := m.dir.Lock(command)
	if err != nil {
		m.t.Fatal(err)
	}
	version := "older"
	if current {
		home, err := m.dir.Home()
		if err != nil {
			m.t.Fatal(err)
		}
		cfg, err := config.Load(m.dir.Config(), home)
		if err != nil {
			m.t.Fatal(err)
		}
		version = cfg.Fingerprint()
	}
	found := m.found
	if found == "" {
		found = datadir.RepositoryOpened
	}
	lock.ReportVersion(m.version)
	err = lock.UseConfig(version)
	if m.noShare {
		lock.ReportNoShare()
	}
	if !m.silent {
		err = errors.Join(err, lock.ReportRepository(found, m.refused > 0))
	}
	if err != nil {
		m.t.Fatal(err)
	}
	err = lock.ReportMail(m.noMail)
	m.runFor(cmp.Or(m.age, 365*24*time.Hour))
	if err != nil {
		m.t.Fatal(err)
	}
	m.refused--
	m.running = lock
	m.t.Cleanup(m.release)
}

// runFor makes the copy that has the lock one that took it that long ago.
func (m *fakeManager) runFor(age time.Duration) {
	m.t.Helper()
	path := filepath.Join(string(m.dir), "lock")
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		m.t.Fatal(err)
	}
	defer f.Close()
	text, err := io.ReadAll(f)
	if err != nil {
		m.t.Fatal(err)
	}
	since := regexp.MustCompile(`(?m)^since .*$`)
	if !since.Match(text) {
		m.t.Fatalf("no time in the lock: %q", text)
	}
	text = since.ReplaceAll(text, []byte("since "+time.Now().Add(-age).UTC().Format(time.RFC3339Nano)))
	if _, err = f.WriteAt(text, 0); err == nil {
		err = f.Truncate(int64(len(text)))
	}
	if err != nil {
		m.t.Fatal(err)
	}
}

func (m *fakeManager) release() {
	if m.running != nil {
		m.running.Unlock()
		m.running = nil
	}
}

// machine is a computer with a finished setup and a fake background job.
type machine struct {
	t           *testing.T
	dir         datadir.Dir
	folder      string
	job         *fakeManager
	out, errOut bytes.Buffer
	waited      time.Duration
	settings    int // how often the page in System Settings was opened
	program     Program
}

func newMachine(t *testing.T) *machine {
	root := t.TempDir()
	m := &machine{t: t, dir: datadir.Dir(filepath.Join(root, "data")), folder: filepath.Join(root, "docs")}
	if err := errors.Join(m.dir.Create(), os.Mkdir(m.folder, 0o700)); err != nil {
		t.Fatal(err)
	}
	m.configure("target: '" + filepath.Join(root, "backup") + "'\nfolders: [{path: '" + m.folder + "'}]\n")
	home, err := os.UserHomeDir()
	if err := errors.Join(err, m.dir.SetHome(home), (&state.State{MachineID: "m", RecoveryConfirmed: true}).Save(m.dir.State())); err != nil {
		t.Fatal(err)
	}
	store := secrets.InFolder(filepath.Join(root, "secrets"))
	if err := store.Set(secrets.RepoKey, "key"); err != nil {
		t.Fatal(err)
	}
	m.job = &fakeManager{t: t, dir: m.dir}
	m.program = Program{In: strings.NewReader(""), Out: &m.out, Err: &m.errOut, Version: "1", Service: m.job,
		Secrets: func(string, bool) secrets.Store { return store },
		Restic:  func(context.Context, string) (string, error) { return filepath.Join(root, "restic"), nil },
		Mail:    func(config.Alert, func() (string, error)) alert.Mailer { return nil },
		after: func(d time.Duration) <-chan time.Time {
			m.waited += d
			passed := make(chan time.Time, 1)
			passed <- time.Time{}
			return passed
		},
		openAccessSettings: func(context.Context) error { m.settings++; return nil },
		CheckTarget:        func(string) error { return nil }, // or Windows refuses the folder of a test
	}
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return m
}

func (m *machine) configure(text string) {
	m.t.Helper()
	if err := os.WriteFile(m.dir.Config(), []byte(text), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) run(ctx context.Context, command string) int {
	m.out.Reset()
	m.errOut.Reset()
	m.job.did = nil
	return m.program.Main(ctx, []string{"--data-dir", string(m.dir), command})
}

// want runs a command and checks the exit code, parts of what it says and what it did
// with the background job.
func (m *machine) want(code int, command string, did []string, texts ...string) {
	m.t.Helper()
	got := m.run(m.t.Context(), command)
	said := m.out.String() + m.errOut.String()
	if got != code {
		m.t.Errorf("%s: exit code %d, want %d", command, got, code)
	}
	if !slices.Equal(m.job.did, did) {
		m.t.Errorf("%s did %q, want %q", command, m.job.did, did)
	}
	for _, text := range texts {
		if !strings.Contains(said, text) {
			m.t.Errorf("%s does not say %q", command, text)
		}
	}
	if m.t.Failed() {
		m.t.Fatalf("%s said:\n%s", command, said)
	}
}

var replaced = []string{"check", "stop", "install while install has the lock", "start"}

func TestInstall(t *testing.T) {
	m := newMachine(t)
	m.want(0, "install", []string{"check", "install while install has the lock", "start"},
		"  "+m.folder+"\n", "Rootcellar now runs in the background, "+afterRestart+".",
		"/opt/rootcellar/rootcellar", "rootcellar status --data-dir ")
	want := service.Job{DataDir: string(m.dir)}
	if onWindows {
		person, err := m.dir.Person()
		if err != nil || person.ID == "" {
			t.Errorf("made by %+v, %v", person, err)
		}
		want.Approved = datadir.Approval{Folder: paths.Resolve(string(m.dir)), Person: person.ID}
	}
	if m.job.job != want {
		t.Errorf("installed %+v, want %+v", m.job.job, want)
	}
	if m.waited != 0 {
		t.Errorf("waited %v for a job that runs", m.waited)
	}
	// Again, as an update.
	m.want(0, "install", []string{"check while run has the lock", "stop while run has the lock", "install while install has the lock", "start"})
}

func TestInstallRefuses(t *testing.T) {
	t.Run("the check", func(t *testing.T) {
		m := newMachine(t)
		m.job.fails = map[string]error{"check": errors.New("not the right program")}
		m.want(1, "install", []string{"check"}, "not the right program")
	})
	t.Run("no setup", func(t *testing.T) {
		m := newMachine(t)
		if err := os.Remove(m.dir.State()); err != nil {
			t.Fatal(err)
		}
		m.want(1, "install", []string{"check"}, "not set up")
	})
	t.Run("a window", func(t *testing.T) {
		m := newMachine(t)
		m.job.takeLock("run", true)
		m.want(1, "install", []string{"check while run has the lock"}, "window", "Nothing was changed")
		// The same with a job that says it runs: it is started again.
		m.job.status = service.Status{Installed: true, Running: true}
		window := m.job.running
		m.job.running = nil // Stop does not end the window
		m.job.broken = true // so a started job does not take the lock
		defer window.Unlock()
		m.want(1, "install", []string{"check while run has the lock", "stop while run has the lock", "start while run has the lock"}, "window")
	})
	t.Run("another command", func(t *testing.T) {
		m := newMachine(t)
		m.job.takeLock("check", true)
		m.want(1, "install", []string{"check while check has the lock"}, "Wait until it is done", `"rootcellar check"`)
	})
	t.Run("stop fails", func(t *testing.T) {
		m := newMachine(t)
		m.job.status = service.Status{Installed: true, Running: true}
		m.job.fails = map[string]error{"stop": errors.New("it does not stop")}
		m.want(1, "install", []string{"check", "stop", "start"}, "it does not stop")
	})
}

func TestInstallFails(t *testing.T) {
	m := newMachine(t)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.fails = map[string]error{"install": errors.New("the disk is full")}
	m.want(1, "install", replaced, "the disk is full")
	// The job that ran is started again, after the lock is free.
	if !m.job.status.Running {
		t.Error("the job was left stopped")
	}
}

func TestInstallOfAJobThatDoesNotStart(t *testing.T) {
	m := newMachine(t)
	m.job.broken = true
	var lines strings.Builder
	for i := range 25 {
		fmt.Fprintf(&lines, "line %02d\n", i+1)
	}
	if err := os.WriteFile(m.dir.Log(), []byte(lines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	m.want(1, "install", []string{"check", "install while install has the lock", "start"},
		"line 06\n", "line 25\n", "did not start", "No backups are made until this is solved", m.dir.Log())
	if said := m.out.String(); strings.Contains(said, "line 05") || strings.Contains(said, "now runs") {
		t.Errorf("said:\n%s", said)
	}
	if m.waited != time.Minute {
		t.Errorf("waited %v", m.waited)
	}
}

// The job takes a while to take the lock, then to read its configuration, and then to
// open the backups.
func TestInstallWaitsForTheJob(t *testing.T) {
	m := newMachine(t)
	m.job.broken = true
	wait := m.program.after
	var lock *datadir.Lock
	polls := 0
	m.program.after = func(d time.Duration) <-chan time.Time {
		home, err := m.dir.Home()
		if err != nil {
			m.t.Fatal(err)
		}
		cfg, err := config.Load(m.dir.Config(), home)
		polls++
		switch polls {
		case 3:
			var lockErr error
			lock, lockErr = m.dir.Lock("run" + datadir.Hosted)
			err = errors.Join(err, lockErr)
		case 5:
			err = errors.Join(err, lock.UseConfig(cfg.Fingerprint()))
		case 7:
			err = errors.Join(err, lock.ReportRepository(datadir.RepositoryOpened, false))
		}
		if err != nil {
			t.Fatal(err)
		}
		return wait(d)
	}
	t.Cleanup(func() {
		if lock != nil {
			lock.Unlock()
		}
	})
	m.want(0, "install", []string{"check", "install while install has the lock", "start"}, "now runs in the background")
	if polls != 7 || m.waited != 7*startPoll {
		t.Errorf("%d polls, %v", polls, m.waited)
	}
}

func TestInstallOfAJobThatCannotOpenTheBackups(t *testing.T) {
	for _, tc := range []struct {
		found string
		code  int
	}{
		{restic.Offline.String(), 0},
		{restic.WrongPassword.String(), 1},
		{restic.Unknown.String(), 1},
	} {
		t.Run(tc.found, func(t *testing.T) {
			m := newMachine(t)
			m.job.found = tc.found
			if err := os.WriteFile(m.dir.Log(), []byte("the reason\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m.want(tc.code, "install", []string{"check", "install while install has the lock", "start"},
				"is installed", "keeps trying", "the reason\n", "/opt/rootcellar/rootcellar")
			if strings.Contains(m.out.String(), "now runs in the background") || m.waited != time.Minute {
				t.Errorf("waited %v, said:\n%s", m.waited, &m.out)
			}
		})
	}
}

// The first start on Windows downloads restic, which can take longer than install waits.
func TestInstallOfAJobThatIsStillStarting(t *testing.T) {
	m := newMachine(t)
	m.job.silent = true
	m.want(0, "install", installedAnew, "is installed", "still starting", "\n  rootcellar status")
	if said := m.out.String() + m.errOut.String(); strings.Contains(said, "cannot open") || strings.Contains(said, "keeps trying") {
		t.Errorf("said:\n%s", said)
	}
}

// c is a call for the setup of the machine.
func (m *machine) c() *call {
	return &call{Program: m.program, options: options{dataDir: string(m.dir)}, dir: m.dir}
}

func TestStatusBeforeTheDelayedStart(t *testing.T) {
	m := newMachine(t)
	m.job.status = service.Status{Installed: true, Soon: true}
	m.want(0, "status", nil, "starts by itself a few minutes after the computer", `"rootcellar start"`)
	if strings.Contains(m.out.String(), "stopped") {
		t.Errorf("said:\n%s", &m.out)
	}
	m.job.takeLock("check", true)
	m.want(0, "status", nil, "busy with another command", "starts by itself")
}

func TestInstallWaitIsCancelled(t *testing.T) {
	m := newMachine(t)
	m.job.broken = true
	ctx, cancel := context.WithCancel(t.Context())
	m.program.after = func(time.Duration) <-chan time.Time {
		cancel()
		return nil
	}
	if code := m.run(ctx, "install"); code != 1 || !strings.Contains(m.errOut.String(), "stopped before it was done") {
		t.Errorf("exit code %d, errors %q", code, &m.errOut)
	}
	if said := m.out.String(); strings.Contains(said, "log") || strings.Contains(said, "now runs") {
		t.Errorf("said:\n%s", said)
	}
}

func TestInstallIsInterrupted(t *testing.T) {
	for name, tc := range map[string]struct {
		at      string // what Ctrl-C comes during
		ran     bool
		running bool // afterwards
	}{
		"after install":                 {"install", true, true},
		"after install of a new job":    {"install", false, false},
		"while the old one is stopping": {"stop", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.job.status = service.Status{Installed: tc.ran, Running: tc.ran}
			m.job.broken = true // or it may be ready before install looks
			ctx, cancel := context.WithCancel(t.Context())
			m.job.onNote = func(what string) {
				if strings.HasPrefix(what, tc.at) {
					cancel()
					if tc.at == "stop" {
						m.job.fails = map[string]error{"stop": context.Canceled}
					}
				}
			}
			if code := m.run(ctx, "install"); code != 1 || !strings.Contains(m.errOut.String(), "stopped before it was done") {
				t.Errorf("exit code %d, errors %q", code, &m.errOut)
			}
			if m.job.status.Running != tc.running {
				t.Errorf("running %v after %q", m.job.status.Running, m.job.did)
			}
		})
	}
}

// A job with an older configuration is not the one that was installed.
func TestInstallWaitsForThisConfiguration(t *testing.T) {
	m := newMachine(t)
	m.job.broken = true
	wait := m.program.after
	m.program.after = func(d time.Duration) <-chan time.Time {
		if m.job.running == nil {
			m.job.takeLock("run"+datadir.Hosted, false)
		}
		return wait(d)
	}
	m.want(1, "install", []string{"check", "install while install has the lock", "start"}, "did not start", "no log")
}

func TestUninstallStartStop(t *testing.T) {
	m := newMachine(t)
	for _, command := range []string{"start", "stop"} {
		m.want(1, command, nil, `"rootcellar install"`)
	}
	m.job.status = service.Status{Installed: true}
	m.want(0, "start", []string{"start"}, "started")
	m.want(0, "stop", []string{"stop while run has the lock"}, "after the next restart or login", `"rootcellar start"`)
	m.want(0, "uninstall", []string{"uninstall"}, string(m.dir), "still at the target")
	if _, err := os.Stat(m.dir.Config()); err != nil {
		t.Error(err)
	}
}

// There is one job for each user, which may be for another data folder.
func TestJobOfAnotherSetup(t *testing.T) {
	m := newMachine(t)
	other := filepath.Join(filepath.Dir(string(m.dir)), "for anna")
	theirs := service.Status{Installed: true, Running: true, DataDir: other}
	m.job.status = theirs
	m.want(1, "install", []string{"check"}, other, `"rootcellar uninstall" first`)
	if m.out.Len() > 0 {
		t.Errorf("install said:\n%s", &m.out)
	}

	const line = "The background job on this computer backs up another setup, with the data folder "
	m.want(0, "status", nil, line+other, `Start it with "rootcellar run".`)
	m.job.takeLock("run", false)
	m.want(0, "status", nil, line+other, "Stop it and restart it, or the changes are not used.")
	m.job.release()

	m.want(0, "stop", []string{"stop"}, "is stopped", other)
	m.job.broken = true // it takes another lock
	m.want(0, "start", []string{"start"}, "is started", other, "rootcellar status --data-dir "+quoted(other))
	m.want(0, "uninstall", []string{"uninstall"}, "no longer runs", "\n  "+other+"\n")
	if strings.Contains(m.out.String(), string(m.dir)) {
		t.Errorf("uninstall names the wrong folder:\n%s", &m.out)
	}

	// The same folder in another way is not another setup.
	link := filepath.Join(filepath.Dir(string(m.dir)), "link")
	if err := os.Symlink(string(m.dir), link); err != nil {
		t.Skip(err) // Windows without the rights
	}
	m.job.broken = false
	m.job.status = service.Status{Installed: true, DataDir: link}
	m.want(0, "install", []string{"check", "install while install has the lock", "start"})
	m.want(0, "stop", []string{"stop while run has the lock"})
	if strings.Contains(m.out.String(), link) {
		t.Errorf("stop said:\n%s", &m.out)
	}
}

func TestAppIsNamed(t *testing.T) {
	const app = "/Applications/Rootcellar.app"
	m := newMachine(t)
	m.job.other = app
	m.want(0, "install", []string{"check", "install while install has the lock", "start"}, "another copy", app)
	m.job.status.App = app
	m.want(0, "uninstall", []string{"uninstall while run has the lock"}, app, "can still restore", "Trash")
	m.want(0, "uninstall", []string{"uninstall while run has the lock"}, "still at the target")
	if strings.Contains(m.out.String(), "Trash") {
		t.Errorf("it names an app where there is none:\n%s", &m.out)
	}
}

// A person must not have to guess that an update has ended the backups.
func TestInstallCannotStart(t *testing.T) {
	m := newMachine(t)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.fails = map[string]error{"start": errors.New("macOS says no")}
	m.want(1, "install", replaced, "macOS says no", "was installed", "No backups are made until this is solved")
}

func TestUninstallWhenTheJobCannotBeRead(t *testing.T) {
	m := newMachine(t)
	m.job.fails = map[string]error{"query": errors.New("nonsense")}
	m.want(0, "uninstall", []string{"uninstall"}, "no longer runs")
	for _, command := range []string{"start", "stop"} {
		m.want(1, command, nil, "nonsense")
	}
}

func TestNotSupported(t *testing.T) {
	m := newMachine(t)
	m.program.Service = service.None{}
	for _, command := range []string{"install", "uninstall"} {
		m.want(1, command, nil, "not available on this system yet")
	}
	m.want(1, "start", nil, `"rootcellar install"`)
	m.want(0, "status", nil, `Start it with "rootcellar run".`)
}

func TestStatusAndTheBackgroundJob(t *testing.T) {
	const (
		background = "Rootcellar runs in the background."
		starting   = "Rootcellar has started in the background, but does not back up yet. If this does not change within a minute, the log tells why:"
		stopped    = `Rootcellar is installed, but stopped, so nothing is backed up by itself. Start it with "rootcellar start".`
		window     = "Rootcellar runs in a window, and not in the background, so it stops when that is closed."
		running    = "Rootcellar is running.\n"
		none       = `Start it with "rootcellar run".`
		oldWindow  = "Stop it and restart it, or the changes are not used."
		blocked    = "Rootcellar is running in a window. The background job cannot start until you stop it there."
		oldJob     = `Run "rootcellar restart", or the changes are not used.`
	)
	const unknown = "Rootcellar cannot tell whether it runs in the background: cannot tell"
	texts := []string{unknown, background, starting, stopped, window, running, none, oldWindow, blocked, oldJob}
	on, off := service.Status{Installed: true, Running: true}, service.Status{Installed: true}
	for name, tc := range map[string]struct {
		status  service.Status
		holder  string // the command that has the lock
		old     bool   // its configuration
		failing bool
		want    []string
	}{
		"nothing":            {want: []string{none}},
		"window":             {holder: "run", want: []string{window}},
		"old window":         {holder: "run", old: true, want: []string{oldWindow}},
		"job":                {status: on, holder: "run" + datadir.Hosted, want: []string{background}},
		"job starting":       {status: on, want: []string{starting, "service.log"}},
		"job, busy":          {status: on, holder: "check", want: []string{starting}},
		"stopped, old":       {status: off, holder: "run", old: true, want: []string{oldWindow}},
		"old job":            {status: on, holder: "run" + datadir.Hosted, old: true, want: []string{oldJob}},
		"job, but window":    {status: on, holder: "run", want: []string{blocked}},
		"old window, job":    {status: on, holder: "run", old: true, want: []string{oldWindow}},
		"job, query fails":   {holder: "run" + datadir.Hosted, failing: true, want: []string{running, unknown}},
		"stopped":            {status: off, want: []string{stopped}},
		"stopped, window":    {status: off, holder: "run", want: []string{window}},
		"stopped, busy":      {status: off, holder: "check", want: []string{stopped}},
		"query fails":        {status: on, holder: "run", failing: true, want: []string{window, unknown}},
		"query fails, alone": {failing: true, want: []string{unknown}},
		"query fails, busy":  {holder: "check", failing: true, want: []string{unknown}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.job.status = tc.status
			if tc.failing {
				m.job.fails = map[string]error{"query": errors.New("cannot tell")}
			}
			if tc.holder != "" {
				m.job.takeLock(tc.holder, !tc.old)
			}
			m.want(0, "status", nil, append(tc.want, "Last backup", m.program.Version)...)
			for _, text := range texts {
				if !slices.Contains(tc.want, text) && strings.Contains(m.out.String(), text) {
					t.Errorf("says %q:\n%s", text, &m.out)
				}
			}
		})
	}
}

func TestStopAndStartInTexts(t *testing.T) {
	m := newMachine(t)
	m.job.takeLock("run", false)
	m.want(1, "check", nil, "It must be stopped before this can be done")
	m.want(1, "backup", nil, "Stop it and restart it, and try again")
	// Installed but not running, the copy that runs is in a window.
	m.job.status = service.Status{Installed: true}
	m.want(1, "check", nil, "It must be stopped before this can be done\n")
	m.want(1, "backup", nil, "Stop it and restart it, and try again")
	m.job.status = service.Status{Installed: true, Running: true}
	m.want(1, "backup", nil, "Stop it and restart it, and try again") // the window's copy is not the job
	m.job.release()
	m.job.takeLock("run"+datadir.Hosted, false)
	m.want(1, "check", nil, `Run "rootcellar stop" first, and "rootcellar start" when it is done`)
	m.want(1, "backup", nil, `Run "rootcellar restart", and try again`)

	var out bytes.Buffer
	s := &session{call: &call{Program: m.program, ctx: t.Context(), dir: m.dir}, version: "new"}
	s.Out = &out
	s.mailWorks()
	if want := `Run "rootcellar restart" to use this one.`; !strings.Contains(out.String(), want) {
		t.Errorf("said %q", &out)
	}
}

func TestHostedRun(t *testing.T) {
	stopping := func(m *machine) context.Context {
		ctx, cancel := context.WithCancel(m.t.Context())
		restic := m.program.Restic
		m.program.Restic = func(c context.Context, dir string) (string, error) {
			defer cancel() // stop as soon as everything is ready
			return restic(c, dir)
		}
		return ctx
	}
	logged := func(m *machine) string {
		b, err := os.ReadFile(m.dir.Log())
		if err != nil {
			m.t.Fatal(err)
		}
		return string(b)
	}
	t.Run("writes the log", func(t *testing.T) {
		m := newMachine(t)
		m.program.Hosted = true
		if code := m.run(stopping(m), "run"); code != 0 {
			t.Fatal(code, &m.errOut)
		}
		for _, text := range []string{"started, with 1 folder", "stopped"} {
			if !strings.Contains(logged(m), text) {
				t.Errorf("no %q in\n%s", text, logged(m))
			}
		}
		if m.out.Len()+m.errOut.Len() > 0 {
			t.Errorf("said %q and %q", &m.out, &m.errOut)
		}
	})
	t.Run("a broken configuration", func(t *testing.T) {
		m := newMachine(t)
		m.program.Hosted = true
		m.configure("folders: nonsense\n")
		m.want(1, "run", nil)
		if got := logged(m); !strings.Contains(got, "rootcellar: ") || !strings.Contains(got, "nonsense") {
			t.Errorf("logged:\n%s", got)
		}
	})
	t.Run("the advice", func(t *testing.T) {
		m := newMachine(t)
		m.program.Hosted = true
		newer := `{"Version": 2, "MachineID": "a", "RecoveryConfirmed": true}`
		if err := os.WriteFile(m.dir.State(), []byte(newer), 0o600); err != nil {
			t.Fatal(err)
		}
		m.want(1, "run", nil)
		if got := logged(m); !strings.Contains(got, "Install the newest version") {
			t.Errorf("logged:\n%s", got)
		}
	})
	t.Run("a person", func(t *testing.T) {
		m := newMachine(t)
		if code := m.run(stopping(m), "run"); code != 0 {
			t.Fatal(code, &m.errOut)
		}
		if _, err := os.Stat(m.dir.Log()); !os.IsNotExist(err) || !strings.Contains(m.errOut.String(), "stopped") {
			t.Errorf("a log: %v; said %q", err, &m.errOut)
		}
	})
	t.Run("the log is a folder", func(t *testing.T) {
		m := newMachine(t)
		m.program.Hosted = true
		if err := os.Mkdir(m.dir.Log(), 0o700); err != nil {
			t.Fatal(err)
		}
		if code := m.run(stopping(m), "run"); code != 0 {
			t.Fatal(code, &m.errOut)
		}
		for _, text := range []string{"the log cannot be written", "started, with 1 folder"} {
			if !strings.Contains(m.errOut.String(), text) {
				t.Errorf("no %q in %q", text, &m.errOut)
			}
		}
	})
	t.Run("the log cannot be written", func(t *testing.T) {
		if _, err := os.Stat("/dev/full"); err != nil {
			t.Skip("needs a file that is always full")
		}
		m := newMachine(t)
		m.program.Hosted = true
		if err := os.Symlink("/dev/full", m.dir.Log()); err != nil {
			t.Fatal(err)
		}
		if code := m.run(stopping(m), "run"); code != 0 {
			t.Fatal(code, &m.errOut)
		}
	})
}

// What the copy that runs tells install about the backups.
func TestRunTellsWhetherTheBackupsOpen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake restic is a shell script")
	}
	for name, tc := range map[string]struct {
		script, want string
		emptyTarget  bool
	}{
		"opened":            {script: "exit 0", want: datadir.RepositoryOpened},
		"locked":            {script: "exit 11", want: datadir.RepositoryOpened},
		"no connection":     {script: "echo 'Fatal: could not connect to the server' >&2; exit 1", want: "offline"},
		"disk not there":    {script: "exit 10", want: "offline", emptyTarget: true},
		"wrong password":    {script: "exit 12", want: "wrong-password"},
		"no answer in time": {script: "exec sleep 60", want: "offline"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			target := filepath.Join(filepath.Dir(string(m.dir)), "backup")
			if err := os.Mkdir(target, 0o700); err != nil {
				t.Fatal(err)
			}
			if !tc.emptyTarget {
				if err := os.WriteFile(filepath.Join(target, "config"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			bin := filepath.Join(t.TempDir(), "restic")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			m.program.Restic = func(context.Context, string) (string, error) { return bin, nil }
			if name == "no answer in time" {
				was := openLimit
				openLimit = 100 * time.Millisecond
				t.Cleanup(func() { openLimit = was })
			}
			m.program.Hosted = true
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan int)
			go func() { done <- m.run(ctx, "run") }()
			var holder datadir.HeldError
			for end := time.Now().Add(20 * time.Second); holder.Repository == "" && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				holder, _ = m.dir.Holder()
			}
			cancel()
			if code := <-done; code != 0 || holder.Repository != tc.want || holder.Command != "run" || holder.Config == "" {
				t.Errorf("exit code %d, holder %+v, errors %q", code, holder, &m.errOut)
			}
			b, err := os.ReadFile(m.dir.Log())
			if logged := strings.Contains(string(b), "cannot be opened"); err != nil || logged == (tc.want == datadir.RepositoryOpened) {
				t.Errorf("logged %q, %v", b, err)
			}
		})
	}
}

// laterStored has the password for mail only when the lock has said that it is missing.
type laterStored struct {
	secrets.Store
	dir    datadir.Dir
	stored *atomic.Bool
}

func (l laterStored) Get(name string) (string, error) {
	if name != secrets.SMTPPassword {
		return l.Store.Get(name)
	}
	if holder, _ := l.dir.Holder(); holder.NoMail {
		l.stored.Store(true)
	}
	if !l.stored.Load() {
		return "", secrets.ErrNotFound
	}
	return "secret", nil
}

func TestRunTellsWhetherItHasThePasswordForMail(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake restic is a shell script")
	}
	m := newMachine(t)
	withMail(m)
	bin := filepath.Join(t.TempDir(), "restic")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 12\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	store := laterStored{m.program.Secrets("", false), m.dir, new(atomic.Bool)}
	m.program.Secrets = func(string, bool) secrets.Store { return store }
	m.program.Mail = func(config.Alert, func() (string, error)) alert.Mailer { return noMailer{} }
	m.program.Restic = func(context.Context, string) (string, error) { return bin, nil }
	m.program.Hosted = true
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan int)
	go func() { done <- m.run(ctx, "run") }()
	solved := false
	for end := time.Now().Add(20 * time.Second); !solved && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		holder, _ := m.dir.Holder()
		solved = store.stored.Load() && holder.Repository != "" && !holder.NoMail
	}
	cancel()
	if code := <-done; code != 0 || !store.stored.Load() || !solved {
		t.Errorf("exit code %d, told that it is missing: %v, and then that it is there: %v", code, store.stored.Load(), solved)
	}
}

type noMailer struct{}

func (noMailer) Send(context.Context, string, string) error { return nil }

var installedAnew = []string{"check", "install while install has the lock", "start"}

func TestInstallAsksForAccess(t *testing.T) {
	const (
		app       = "/Applications/Rootcellar.app"
		notBacked = "Mail, Messages and Safari"
		page      = "System Settings, Privacy & Security, Full Disk Access"
	)
	again := append(slices.Clone(installedAnew), "stop while run has the lock", "start")
	for name, tc := range map[string]struct {
		refused  int // as in fakeManager
		found    string
		typed    string
		did      []string
		settings int
		says     []string
		not      []string
	}{
		"it has it": {0, "", "", installedAnew, 0, nil, []string{"Full Disk Access"}},
		"turned on": {1, "", "\n", again, 1,
			[]string{"now runs in the background", notBacked, page, app, "Press Enter", "now has Full Disk Access"}, []string{"does not have"}},
		"not turned on": {2, "", "\n", again, 1,
			[]string{"now runs in the background", page, "still does not have Full Disk Access", notBacked, `"rootcellar restart"`}, []string{"now has"}},
		"nobody answers": {1, "", "", installedAnew, 1,
			[]string{"now runs in the background", page, "does not have Full Disk Access", `"rootcellar restart"`}, []string{"now has"}},
		"offline": {1, restic.Offline.String(), "\n", again, 1,
			[]string{"has not opened the backups yet", page, "now has Full Disk Access"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.program.In = strings.NewReader(tc.typed)
			m.job.refused, m.job.found, m.job.status.App = tc.refused, tc.found, app
			m.want(0, "install", tc.did, tc.says...)
			said := m.out.String()
			for _, text := range tc.not {
				if strings.Contains(said, text) {
					t.Errorf("says %q:\n%s", text, said)
				}
			}
			if m.settings != tc.settings || !m.job.status.Running {
				t.Errorf("opened the settings %d times, running %v", m.settings, m.job.status.Running)
			}
		})
	}
}

// On a new computer, the answer decides if the first backup waits.
func TestInstallWaitsForAccess(t *testing.T) {
	for typed, without := range map[string]bool{"\n": true, "": false} {
		m := newMachine(t)
		m.save(func(s *state.State) { s.Folders = nil })
		m.program.In = strings.NewReader(typed)
		m.job.refused = 2
		says, did := "so the first backup waits", slices.Clone(installedAnew)
		if without {
			says = "still does not have Full Disk Access"
		}
		if without {
			did = append(did, "stop while run has the lock", "start")
		}
		m.want(0, "install", did, "The first backup waits until", says)
		if got := m.dir.WithoutAccessRequested(); got != without {
			t.Errorf("typed %q: goes on without the access: %v", typed, got)
		}
	}
}

// The answer counts also if the job is too slow to tell what it found.
func TestInstallGoesOnWithoutAnAnswerAboutAccess(t *testing.T) {
	m := newMachine(t)
	m.save(func(s *state.State) { s.Folders = nil })
	m.program.In = strings.NewReader("\n")
	m.job.refused = 1
	m.program.openAccessSettings = func(context.Context) error { m.job.silent = true; return nil }
	m.want(0, "install", append(slices.Clone(installedAnew), "stop while run has the lock", "start"), "has not told yet")
	if !m.dir.WithoutAccessRequested() {
		t.Error("the first backup still waits")
	}
}

// After the answer, a job that does not start must not look like one that has the access.
func TestInstallCannotRestartForAccess(t *testing.T) {
	for name, tc := range map[string]struct {
		breaks func(m *machine)
		did    []string
		says   string
	}{
		"start fails": {func(m *machine) { m.job.fails = map[string]error{"start": errors.New("macOS says no")} },
			[]string{"stop while run has the lock", "start"}, "macOS says no"},
		"it does not run": {func(m *machine) { m.job.broken = true },
			[]string{"stop while run has the lock", "start"}, "did not start within"},
		"stop fails": {func(m *machine) { m.job.fails = map[string]error{"stop": errors.New("it does not stop")} },
			[]string{"stop while run has the lock", "start while run has the lock"}, "it does not stop"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.program.In = strings.NewReader("\n")
			m.job.refused = 1
			m.program.openAccessSettings = func(context.Context) error {
				tc.breaks(m)
				if name == "stop fails" {
					m.job.broken = true // the one that did not stop has the lock
				}
				return errors.New("no System Settings")
			}
			m.want(1, "install", append(slices.Clone(installedAnew), tc.did...), tc.says)
			if strings.Contains(m.out.String(), "now has Full Disk Access") {
				t.Errorf("said:\n%s", &m.out)
			}
		})
	}
}

// A job that is slow to look has not said no.
func TestInstallGetsNoAnswerAboutAccess(t *testing.T) {
	m := newMachine(t)
	m.program.In = strings.NewReader("\n")
	m.job.refused = 1
	m.program.openAccessSettings = func(context.Context) error { m.job.silent = true; return nil }
	m.want(0, "install", append(slices.Clone(installedAnew), "stop while run has the lock", "start"),
		"has not told yet if it has the access", "rootcellar status --data-dir ")
	if strings.Contains(m.out.String(), "now has Full Disk Access") {
		t.Errorf("said:\n%s", &m.out)
	}
}

// Ctrl-C at the question leaves a job that runs.
func TestInstallIsInterruptedAtTheQuestion(t *testing.T) {
	m := newMachine(t)
	m.job.refused = 1
	reader, writer := io.Pipe() // nobody types anything
	defer writer.Close()
	m.program.In = reader
	ctx, cancel := context.WithCancel(t.Context())
	m.program.openAccessSettings = func(context.Context) error { cancel(); return nil }
	if code := m.run(ctx, "install"); code != 1 || !m.job.status.Running || !slices.Equal(m.job.did, installedAnew) {
		t.Errorf("exit code %d, running %v, did %q", code, m.job.status.Running, m.job.did)
	}
}

// The copy that runs tells install about the access together with the backups, and status
// shows it. The probe is a folder that nobody may read, as a test cannot turn the access off.
func TestRunTellsAboutTheAccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake restic is a shell script")
	}
	m := newMachine(t)
	home, was := filepath.Dir(m.folder), access.Probes
	if err := m.dir.SetHome(home); err != nil {
		t.Fatal(err)
	}
	access.Probes = []string{"docs/Mail"}
	t.Cleanup(func() { access.Probes = was })
	mail := filepath.Join(m.folder, "Mail")
	if err := os.Mkdir(mail, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(mail, 0o700) })
	if _, err := os.ReadDir(mail); err == nil {
		t.Skip("root can read it")
	}
	bin := filepath.Join(t.TempDir(), "restic")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\ncase \"$*\" in *backup*) touch '"+filepath.Join(filepath.Dir(m.folder), "restic-ran")+"'; exec sleep 60;; esac\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	m.program.Restic = func(context.Context, string) (string, error) { return bin, nil }

	const problem = "macOS does not let Rootcellar read all files"
	run := func(hosted, reported, saved bool) {
		t.Helper()
		m.program.Hosted = hosted
		ctx, cancel := context.WithCancel(t.Context())
		// Its state is saved during the first backup, and later than the access is looked at.
		done := make(chan int)
		started := make(chan struct{}, 1)
		bin := filepath.Join(filepath.Dir(m.folder), "restic-ran")
		os.Remove(bin)
		go func() { done <- m.run(ctx, "run") }()
		go func() {
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(bin); err == nil {
					break
				}
			}
			started <- struct{}{}
		}()
		<-started
		holder, _ := m.dir.Holder()
		cancel()
		code := <-done
		st, err := state.Load(m.dir.State())
		if err != nil {
			t.Fatal(err)
		}
		if code != 0 || holder.NoFullAccess != reported || (holder.Repository != "") != hosted || st.NoFullAccess != saved {
			t.Errorf("hosted %v: exit code %d, holder %+v, saved %v", hosted, code, holder, st.NoFullAccess)
		}
	}
	run(false, false, false) // by hand, it is about the terminal
	run(true, true, true)
	m.job.status = service.Status{Installed: true}
	m.want(0, "status", nil, problem, mail,
		`What to do: Open System Settings, Privacy & Security, Full Disk Access, and turn on Rootcellar. If it is not in the list, click + and choose it. If macOS offers to give access to some folders only, choose full access. Then run "rootcellar restart".`)
	m.job.status = service.Status{}
	m.want(0, "status", nil)
	if strings.Contains(m.out.String(), problem) {
		t.Errorf("without a job, it said:\n%s", &m.out)
	}
	if err := os.Chmod(mail, 0o700); err != nil {
		t.Fatal(err)
	}
	run(false, false, true)
	run(true, false, false)
	m.job.status = service.Status{Installed: true}
	m.want(0, "status", nil)
	if strings.Contains(m.out.String(), problem) {
		t.Errorf("said:\n%s", &m.out)
	}
}

// What the job could not do is of no interest when there is no job.
func TestUninstallForgetsTheProblemsOfTheJob(t *testing.T) {
	m := newMachine(t)
	m.job.status = service.Status{Installed: true}
	if err := (&state.State{MachineID: "m", RecoveryConfirmed: true, NoFullAccess: true, Reported: []string{"access", "target"},
		Problems: map[string]state.Problem{"access": {Kind: "no-full-access"}, "start": {Kind: "cannot-start"}, "target": {Kind: "offline"}}}).Save(m.dir.State()); err != nil {
		t.Fatal(err)
	}
	m.want(0, "status", nil, "macOS does not let", "Rootcellar cannot start the backups", "cannot be reached")
	m.want(0, "uninstall", []string{"uninstall"})
	st, err := state.Load(m.dir.State())
	if err != nil {
		t.Fatal(err)
	}
	if st.NoFullAccess || !slices.Equal(st.Reported, []string{"target"}) || len(st.Problems) != 1 || st.Problems["target"].Kind != "offline" {
		t.Errorf("left %+v", st)
	}
}

type mailbox struct {
	mu       sync.Mutex
	sent     []string // the subjects
	bodies   []string
	password func() (string, error)
}

func (b *mailbox) Send(_ context.Context, subject, body string) error {
	if _, err := b.password(); err != nil {
		return fmt.Errorf("the mail password: %w", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sent, b.bodies = append(b.sent, subject), append(b.bodies, body)
	return nil
}

func (b *mailbox) mails() (subjects, bodies []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.sent), slices.Clone(b.bodies)
}

// The job has nobody who looks at it, so it goes on trying, and sends a mail.
func TestJobWithoutTheKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake restic is a shell script")
	}
	for name, noPassword := range map[string]bool{"mail works": false, "no mail password": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newMachine(t)
				m.program.after = nil
				m.program.Hosted = true
				b, err := os.ReadFile(m.dir.Config())
				if err != nil {
					t.Fatal(err)
				}
				user := ""
				if noPassword {
					user = ", smtp_user: me"
				}
				m.configure(string(b) + "alert: {mail_to: me@example.com, smtp_host: mail.example.com" + user + "}\n")
				store := m.program.Secrets("", false)
				if err := store.Delete(secrets.RepoKey); err != nil {
					t.Fatal(err)
				}
				box := &mailbox{}
				m.program.Mail = func(_ config.Alert, password func() (string, error)) alert.Mailer {
					box.password = password
					if !noPassword {
						box.password = func() (string, error) { return "", nil }
					}
					return box
				}
				bin := filepath.Join(t.TempDir(), "restic")
				if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				m.program.Restic = func(context.Context, string) (string, error) { return bin, nil }

				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan int)
				go func() { done <- m.run(ctx, "run") }()
				time.Sleep(time.Second) // install does not wait for long
				synctest.Wait()
				if h, held := m.dir.Holder(); !held || h.Repository != "cannot-start" || h.Config == "" {
					t.Errorf("holder %+v", h)
				}
				for command, want := range map[string]string{
					"status": "Rootcellar runs in the background, but cannot start the backups.",
					"backup": "It makes this one when that is solved.",
				} {
					if code := m.run(t.Context(), command); code != 0 || !strings.Contains(m.out.String(), want) {
						t.Errorf("%s: exit code %d:\n%s", command, code, m.out.String())
					}
				}
				time.Sleep(14 * time.Minute)
				synctest.Wait()
				if sent, _ := box.mails(); len(sent) > 0 {
					t.Errorf("mails %q after 14 minutes", sent)
				}
				time.Sleep(time.Hour)
				synctest.Wait()
				st, err := state.Load(m.dir.State())
				if err != nil || st.Problems["start"].Kind != "cannot-start" {
					t.Errorf("state %+v, %v", st, err)
				}
				host := hostName()
				want := []string{"Rootcellar on " + host + ": Rootcellar cannot start the backups"}
				if noPassword {
					want = nil
				}
				if sent, _ := box.mails(); !slices.Equal(sent, want) {
					t.Errorf("mails %q, want %q", sent, want)
				}
				if err := store.Set(secrets.RepoKey, "key"); err != nil {
					t.Fatal(err)
				}
				time.Sleep(3 * time.Minute)
				synctest.Wait()
				// The fake restic then finds no backups, which is told first in the same mail.
				sent, bodies := box.mails()
				if noPassword && len(sent) > 0 || !noPassword && (len(sent) != 2 || !strings.Contains(bodies[1], "Solved: Rootcellar cannot start the backups.")) {
					t.Errorf("mails %q", sent)
				}
				if h, _ := m.dir.Holder(); h.Repository == "" || h.Repository == "cannot-start" {
					t.Errorf("holder %+v", h)
				}
				cancel()
				if code := <-done; code != 0 {
					t.Errorf("exit code %d", code)
				}
				if st, err := state.Load(m.dir.State()); err != nil || st.Problems["start"].Kind != "" {
					t.Errorf("state %+v, %v", st, err)
				}
				logged, _ := os.ReadFile(m.dir.Log())
				if n := strings.Count(string(logged), "has no key to the backups"); n != 1 {
					t.Errorf("told %d times:\n%s", n, logged)
				}
				if got := strings.Contains(string(logged), "The password for the mail server is not stored"); got != noPassword {
					t.Errorf("about the password %v:\n%s", got, logged)
				}
			})
		})
	}
}

// By hand, a person sees at once what is wrong.
func TestRunByHandWithoutTheKey(t *testing.T) {
	m := newMachine(t)
	if err := m.program.Secrets("", false).Delete(secrets.RepoKey); err != nil {
		t.Fatal(err)
	}
	m.want(1, "run", nil, "has no key to the backups")
	m.want(0, "status", nil)
	if strings.Contains(m.out.String(), "cannot start the backups") {
		t.Errorf("said:\n%s", &m.out)
	}
}

// Nobody can be mailed about a configuration that cannot be read.
func TestStatusOfABrokenConfiguration(t *testing.T) {
	m := newMachine(t)
	m.job.takeLock("run", true)
	m.configure("folders: nonsense\n")
	m.want(1, "status", nil, "nonsense", "goes on with the configuration as it was before")
	m.job.release()
	m.want(1, "status", nil, "nonsense", "No backups are made until this is solved", "no mail about it")
}

func TestStartRefusesAWindow(t *testing.T) {
	m := newMachine(t)
	m.job.takeLock("run", true)
	for _, running := range []bool{false, true} { // launchd may be about to try again
		m.job.status = service.Status{Installed: true, Running: running}
		m.want(1, "start", nil, "It may be in another window. Stop it there. Nothing was changed", "\n  "+m.c().commandHere("start")+"\n")
	}
	m.job.release()
	m.want(0, "start", []string{"start"}, "started")
	m.job.broken = true // or it would take its lock again
	m.want(0, "start", []string{"start while run has the lock"}, "started")
}

func TestInstallTellsTheVersions(t *testing.T) {
	m := newMachine(t)
	m.want(0, "install", installedAnew, "The installed program is version 0.1.42:")
	m.job.before = "0.1.7"
	m.want(0, "install", replacedWhileRunning, "The installed program is version 0.1.42, in place of 0.1.7:")
}

var replacedWhileRunning = []string{"check while run has the lock", "stop while run has the lock", "install while install has the lock", "start"}

// The program is inside the app, so the shell does not find it.
func TestInstallShowsTheAlias(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the line is for the shell of a Mac, and Windows has other quotes")
	}
	was := onMac
	t.Cleanup(func() { onMac = was })
	const line = "  echo 'alias rootcellar=/opt/rootcellar/rootcellar' >> ~/.zshrc\n"
	for _, onMac = range []bool{true, false} {
		m := newMachine(t)
		m.want(0, "install", installedAnew)
		if strings.Contains(m.out.String(), line) != onMac {
			t.Errorf("on a Mac %v, said:\n%s", onMac, &m.out)
		}
	}
}

func TestAliasWorksInTheShell(t *testing.T) {
	shell, err := exec.LookPath("zsh")
	if err != nil {
		if shell, err = exec.LookPath("bash"); err != nil {
			t.Skip("no shell")
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("it is for the shell of a Mac")
	}
	for _, folder := range []string{"plain", "with space", "o'brien & $co"} {
		home := t.TempDir()
		program := filepath.Join(home, folder, "rootcellar")
		if err := errors.Join(os.Mkdir(filepath.Dir(program), 0o700), os.WriteFile(program, []byte("#!/bin/sh\necho \"it is $1\"\n"), 0o700)); err != nil {
			t.Fatal(err)
		}
		// Bash only knows aliases in a script if it is told so.
		script := aliasLine(program) + "\nshopt -s expand_aliases 2>/dev/null\n. ~/.zshrc\neval 'rootcellar here'\n"
		cmd := exec.Command(shell, "-c", script)
		cmd.Env = append(os.Environ(), "HOME="+home)
		if b, err := cmd.CombinedOutput(); err != nil || string(b) != "it is here\n" {
			t.Errorf("%s: %q, %v, from:\n%s", folder, b, err, script)
		}
	}
}

// Starting what is not there would only hide what must be done.
func TestInstallLeavesNoApp(t *testing.T) {
	m := newMachine(t)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.fails = map[string]error{"install": fmt.Errorf("the old app is in the way: %w", service.ErrNoApp)}
	for on, what := range map[bool]string{true: "downloaded program", false: "downloaded app"} {
		setOnWindows(t, on)
		m.job.status.Running = true
		m.want(1, "install", []string{"check", "stop", "install while install has the lock"},
			"the old app is in the way", "No backups are made until this is solved", what)
	}
}

func TestStartCommand(t *testing.T) {
	m := newMachine(t)
	c := &call{Program: m.program, options: options{dataDir: "/data"}}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.startCommand(), quotedProgram(program)+" install --data-dir /data"; got != want {
		t.Errorf("in the app: %s, want %s", got, want)
	}
	m.job.fails = map[string]error{"check": errors.New("not in the app")}
	if got, want := c.startCommand(), "rootcellar run --data-dir /data"; got != want {
		t.Errorf("elsewhere: %s, want %s", got, want)
	}
	m.job.fails["check"] = fmt.Errorf("%w. Open another window", service.ErrNotAdministrator)
	if got, want := c.startCommand(), quotedProgram(program)+" install --data-dir /data\n\n"; !strings.HasPrefix(got, want) || !strings.Contains(got, "Run as administrator") {
		t.Errorf("without the rights: %s", got)
	}
}

func TestHelpOfInstall(t *testing.T) {
	if !strings.Contains(usage(), "Run in the background, "+afterRestart+".") {
		t.Error(usage())
	}
}
