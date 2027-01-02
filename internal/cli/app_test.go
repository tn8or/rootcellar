// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

// untouchable fails the test if the overview does more than look.
type untouchable struct {
	secrets.Store
	t *testing.T
}

func (u untouchable) Get(name string) (string, error) {
	u.t.Errorf("the secret %s was read", name)
	return "", secrets.ErrNotFound
}

func (u untouchable) Send(context.Context, string, string) error {
	u.t.Error("a mail was sent")
	return nil
}

// app returns an App for the setup of the machine. It fails the test if it starts restic,
// reads a secret, sends a mail or prints anything.
func (m *machine) app() *App {
	p := m.program
	p.In, p.Out, p.Err = nil, failingWriter{m.t}, failingWriter{m.t}
	p.Secrets = func(string, bool) secrets.Store { return untouchable{t: m.t} }
	p.Restic = func(context.Context, string) (string, error) {
		m.t.Error("restic was asked for")
		return "", errors.New("no restic")
	}
	p.Mail = func(config.Alert, func() (string, error)) alert.Mailer { return untouchable{t: m.t} }
	return NewApp(p, string(m.dir))
}

type failingWriter struct{ t *testing.T }

func (w failingWriter) Write(b []byte) (int, error) {
	w.t.Errorf("printed %q", b)
	return len(b), nil
}

var _ io.Writer = failingWriter{}

func (m *machine) overview(a *App) Overview {
	m.t.Helper()
	o, err := a.Overview(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	return o
}

func (m *machine) save(change func(*state.State)) {
	m.t.Helper()
	now := time.Now()
	st := &state.State{MachineID: "m", RecoveryConfirmed: true, Folders: map[string]state.FolderState{
		m.folder: {LastSuccess: now.Add(-12 * time.Minute), LastAttempt: now.Add(-11 * time.Minute), NoSuccessSince: now.Add(-11 * time.Minute)}}}
	for _, u := range engine.UpkeepOf(st) {
		u.State.LastSuccess, u.State.NoSuccessSince = now, now
	}
	if change != nil {
		change(st)
	}
	if err := st.Save(m.dir.State()); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) setFolder(f state.FolderState) {
	m.t.Helper()
	m.save(func(st *state.State) { st.Folders[m.folder] = f })
}

// Each way that the backups can be, with what a person is told first.
func TestOverviewLevel(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	const day = 24 * time.Hour
	on, off := service.Status{Installed: true, Running: true}, service.Status{Installed: true}
	const hosted = "run" + datadir.Hosted
	overdue := state.FolderState{LastSuccess: ago(4 * day), LastAttempt: ago(4 * day), NoSuccessSince: ago(4 * day)}
	running := state.FolderState{LastSuccess: ago(day), NoSuccessSince: ago(day), LastAttempt: ago(time.Minute)}
	rejected := map[string]state.Problem{engine.TargetProblem: {Since: ago(time.Hour), Kind: restic.AuthRejected.String(), Text: "no"}}
	for name, tc := range map[string]struct {
		job     service.Status
		holder  string // the command that has the lock
		old     bool   // its configuration
		found   string
		failing bool          // the system does not tell about the job
		age     time.Duration // of the lock; 0 for long
		noShare bool
		noMail  bool
		state   func(*state.State)
		prepare func(*machine)

		setup, level, service string
		headline              string // a part of it
		causes                int
		note                  string // a part of one
	}{
		"well": {job: on, holder: hosted, level: "ok", service: "running", headline: "Last backup 11 minutes ago"},
		"well, and only the lock says that it runs": {holder: hosted, failing: true, level: "ok", service: "running"},

		"stopped":           {job: off, level: "stopped", service: "stopped", headline: "Backups are stopped", causes: 1},
		"missing":           {level: "stopped", service: "missing", headline: "Nothing is backed up by itself", causes: 1},
		"unknown":           {failing: true, level: "unknown", service: "unknown", headline: "cannot tell"},
		"starting":          {job: on, level: "working", service: "starting", headline: "is starting"},
		"soon":              {job: service.Status{Installed: true, Soon: true}, level: "working", service: "starting", headline: "in a few minutes"},
		"stopped, busy":     {job: off, holder: "check", level: "stopped", service: "stopped", causes: 1},
		"starting, busy":    {job: on, holder: "check", level: "working", service: "starting"},
		"unknown, busy":     {failing: true, holder: "check", level: "unknown", service: "unknown"},
		"cannot start":      {job: on, holder: hosted, found: restic.CannotStart.String(), level: "stopped", service: "running", headline: "cannot start the backups"},
		"older settings":    {job: on, holder: hosted, old: true, level: "attention", service: "running", headline: "not used yet", causes: 1},
		"window":            {holder: "run", level: "attention", service: "window", headline: "when a window is closed", causes: 1},
		"window, installed": {job: off, holder: "run", level: "attention", service: "window", causes: 1},
		"window, job waits": {job: on, holder: "run", level: "attention", service: "window", causes: 1},
		"window, unknown":   {failing: true, holder: "run", level: "attention", service: "window", causes: 1},
		"window, older":     {holder: "run", old: true, level: "attention", service: "window", headline: "2 problems", causes: 2},

		"overdue": {job: on, holder: hosted, state: func(s *state.State) { s.Folders = folders(s, overdue) },
			level: "attention", service: "running", headline: `The folder "docs" has not been backed up for too long`, causes: 1},
		"overdue, and a backup runs": {job: on, holder: hosted, state: func(s *state.State) {
			f := overdue
			f.LastAttempt = ago(time.Minute)
			s.Folders = folders(s, f)
		}, level: "attention", service: "running", causes: 1},
		"overdue, and starting": {job: on, state: func(s *state.State) { s.Folders = folders(s, overdue) },
			level: "attention", service: "starting", causes: 1},
		"overdue, and unknown": {failing: true, state: func(s *state.State) { s.Folders = folders(s, overdue) },
			level: "attention", service: "unknown", causes: 1},
		"overdue, and stopped": {job: off, state: func(s *state.State) { s.Folders = folders(s, overdue) },
			level: "stopped", service: "stopped", headline: "Backups are stopped", causes: 2},
		"a backup runs": {job: on, holder: hosted, state: func(s *state.State) { s.Folders = folders(s, running) },
			level: "working", service: "running", headline: `Backing up "docs"`},
		"a backup by hand, but stopped": {job: off, holder: "backup", state: func(s *state.State) { s.Folders = folders(s, running) },
			level: "stopped", service: "stopped", causes: 1},
		"never backed up": {job: on, holder: hosted, state: func(s *state.State) { s.Folders = nil },
			level: "working", service: "running", headline: `"docs" waits for its first backup`},
		"never backed up, for long": {job: on, holder: hosted, state: func(s *state.State) {
			s.Folders = folders(s, state.FolderState{NoSuccessSince: ago(4 * day)})
		}, level: "attention", service: "running", causes: 1},
		"a backup from the future": {job: on, holder: hosted, state: func(s *state.State) {
			s.Folders = folders(s, state.FolderState{LastSuccess: now.Add(day), NoSuccessSince: now.Add(day)})
		}, level: "attention", service: "running", headline: "clock of this computer seems to have been changed"},
		"a backup that ended just now": {job: on, holder: hosted, state: func(s *state.State) {
			s.Folders = folders(s, state.FolderState{LastSuccess: now.Add(20 * time.Second), NoSuccessSince: now.Add(20 * time.Second)})
		}, level: "ok", service: "running", headline: "Last backup just now"},
		"rejected": {job: on, holder: hosted, state: func(s *state.State) { s.Problems = rejected },
			level: "attention", service: "running", headline: "The backup storage rejects the login", causes: 1},
		"rejected, and tried again now": {job: on, holder: hosted, state: func(s *state.State) {
			s.Problems, s.Folders = rejected, folders(s, running)
		}, level: "working", service: "running"},
		"offline": {job: on, holder: hosted, state: func(s *state.State) {
			s.Problems = map[string]state.Problem{engine.TargetProblem: {Since: ago(time.Hour), Kind: restic.Offline.String(), Text: "no"}}
		}, level: "attention", service: "running", headline: "cannot be reached"}, // which goes away by itself
		"two problems": {job: on, holder: hosted, state: func(s *state.State) {
			s.Problems, s.Folders = rejected, folders(s, overdue)
		}, level: "attention", service: "running", headline: "2 problems need attention", causes: 2},

		// What the job found when it started, before it has tried a backup.
		"found a closed door": {job: on, holder: hosted, found: restic.AuthRejected.String(), age: time.Minute,
			level: "attention", service: "running", headline: "The backup storage rejects the login", causes: 1},
		"found a wrong password": {job: on, holder: hosted, found: restic.WrongPassword.String(), age: time.Minute,
			level: "attention", service: "running", headline: "This computer can no longer open the backups", causes: 1},
		"found something unknown": {job: on, holder: hosted, found: restic.Unknown.String(), age: time.Minute,
			level: "attention", service: "running", headline: "The backup fails"},
		"found no network": {job: on, holder: hosted, found: restic.Offline.String(), age: time.Minute,
			level: "ok", service: "running", note: "could not be reached when Rootcellar started"},
		"found no share": {job: on, holder: hosted, noShare: true, age: time.Minute,
			level: "attention", service: "running", headline: "A network share cannot be opened", causes: 1},
		"found a closed door, and then got in": {job: on, holder: hosted, found: restic.AuthRejected.String(), noShare: true, age: time.Hour,
			level: "ok", service: "running"},
		"found a closed door, as the last backup did": {job: on, holder: hosted, found: restic.AuthRejected.String(), age: time.Minute,
			state: func(s *state.State) { s.Problems = rejected }, level: "attention", service: "running", causes: 1},
		"found a closed door, and tries": {job: on, holder: hosted, found: restic.AuthRejected.String(), age: 2 * time.Minute,
			state: func(s *state.State) { s.Folders = folders(s, running) }, level: "working", service: "running"},

		// A backup that the power cut off has neither succeeded nor failed.
		"cut off": {job: on, holder: hosted, age: 30 * time.Second, state: func(s *state.State) { s.Folders = folders(s, running) },
			level: "ok", service: "running"},
		"cut off, and rejected": {job: on, holder: hosted, age: 30 * time.Second, state: func(s *state.State) {
			s.Problems, s.Folders = rejected, folders(s, running)
		}, level: "attention", service: "running", headline: "The backup storage rejects the login", causes: 1},

		// The copy runs now, but nothing starts it the next time.
		"runs, but not installed": {holder: hosted, level: "attention", service: "running", headline: "end when this computer restarts", causes: 1},
		"runs, but another setup is installed": {job: service.Status{Installed: true, Running: true, DataDir: filepath.Join(t.TempDir(), "other")}, holder: hosted,
			level: "attention", service: "running", headline: "end when this computer restarts", causes: 1},
		"runs with older settings, but not installed": {holder: hosted, old: true, level: "attention", service: "running", headline: "end when this computer restarts", causes: 1},

		"no password for mail": {job: on, holder: hosted, noMail: true, prepare: withMail,
			level: "attention", service: "running", headline: "No mail can be sent", causes: 1},
		"no password for mail, and one waits": {job: on, holder: hosted, noMail: true, prepare: withMail,
			state: func(s *state.State) { s.MailError = state.MailError{At: ago(time.Hour), Text: "no password"} },
			level: "attention", service: "running", headline: "No mail can be sent", causes: 1},

		"not set up": {prepare: func(m *machine) { os.Remove(m.dir.Config()) },
			setup: "none", level: "stopped", service: "missing", headline: "not set up yet", causes: 1},
		"no state": {job: on, holder: hosted, prepare: func(m *machine) { os.Remove(m.dir.State()) },
			setup: "unfinished", level: "stopped", service: "missing", causes: 1},
		"no code": {state: func(s *state.State) { s.RecoveryConfirmed = false },
			setup: "unfinished", level: "stopped", service: "missing", headline: "setup is not finished", causes: 1},
		"broken settings": {job: off, prepare: func(m *machine) { m.configure("folders: nonsense\n") },
			setup: "broken", level: "stopped", service: "stopped", headline: "settings cannot be used", causes: 1},
		"broken settings, running": {job: on, holder: hosted, prepare: func(m *machine) { m.configure("folders: nonsense\n") },
			setup: "broken", level: "attention", service: "running", causes: 1},
		"overlapping settings": {job: off, prepare: func(m *machine) {
			m.configure("target: '" + m.folder + "'\nfolders: [{path: '" + m.folder + "'}]\n")
		}, setup: "broken", level: "stopped", service: "stopped", causes: 1},
		"damaged state": {job: on, holder: hosted, prepare: func(m *machine) { os.WriteFile(m.dir.State(), []byte("{"), 0o600) },
			setup: "broken", level: "attention", service: "running", causes: 1},
		"damaged state, stopped": {job: off, prepare: func(m *machine) { os.WriteFile(m.dir.State(), []byte("{"), 0o600) },
			setup: "broken", level: "stopped", service: "stopped", causes: 1},
		"newer state": {job: on, holder: hosted, prepare: func(m *machine) { os.WriteFile(m.dir.State(), []byte(`{"Version": 99}`), 0o600) },
			setup: "broken", level: "attention", service: "running", headline: "Another version", causes: 1},
		"state is a folder": {job: on, holder: hosted, prepare: func(m *machine) {
			os.Remove(m.dir.State())
			os.Mkdir(m.dir.State(), 0o700)
		}, setup: "broken", level: "attention", service: "running", headline: "cannot read its own files", causes: 1},
		// Who cannot read one file may not see the lock either, so nothing is said about that.
		"state is a folder, no lock": {job: off, prepare: func(m *machine) {
			os.Remove(m.dir.State())
			os.Mkdir(m.dir.State(), 0o700)
		}, setup: "broken", level: "attention", service: "unknown", headline: "cannot read its own files", causes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.save(tc.state)
			m.job.status, m.job.found = tc.job, tc.found
			m.job.age, m.job.noShare, m.job.noMail = tc.age, tc.noShare, tc.noMail
			if tc.failing {
				m.job.fails = map[string]error{"query": errors.New("no answer")}
			}
			if tc.noMail {
				tc.prepare(m) // and the job knows that there is mail
			}
			if tc.holder != "" {
				m.job.takeLock(tc.holder, !tc.old)
			}
			if tc.prepare != nil && !tc.noMail {
				tc.prepare(m)
			}
			o := m.overview(m.app())
			if want := [3]string{firstOf(tc.setup, "done"), tc.level, tc.service}; [3]string{o.Setup, o.Level, o.Service} != want ||
				!strings.Contains(o.Headline, tc.headline) || o.Headline == "" || len(o.Causes) != tc.causes {
				text, _ := json.MarshalIndent(o, "", "  ")
				t.Errorf("want %q, %q and %d causes, got %q\n%s", want, tc.headline, tc.causes, o.Causes, text)
			}
			for _, p := range o.Problems {
				if p.Title == "" || p.Do == "" || p.Code == "" {
					t.Errorf("a problem without what to do, or a code: %+v", p)
				}
			}
			if o.HeadlineCode == "" || slices.ContainsFunc(o.Notes, func(n Note) bool { return n.Code == "" || n.Text == "" }) {
				t.Errorf("no code: %q, %+v", o.HeadlineCode, o.Notes)
			}
			if tc.note != "" && !slices.ContainsFunc(o.Notes, func(n Note) bool { return strings.Contains(n.Text, tc.note) }) {
				t.Errorf("no note %q: %+v", tc.note, o.Notes)
			}
			if o.Level == "ok" && len(o.Problems) > 0 {
				t.Errorf("ok with problems: %+v", o.Problems)
			}
		})
	}
}

func withMail(m *machine) {
	m.configure("target: '" + filepath.Join(filepath.Dir(m.folder), "backup") + "'\nfolders: [{path: '" + m.folder + "'}]\n" +
		"alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n")
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// folders gives every folder in s the same state.
func folders(s *state.State, f state.FolderState) map[string]state.FolderState {
	all := map[string]state.FolderState{}
	for path := range s.Folders {
		all[path] = f
	}
	return all
}

// Every combination of how the job, the lock and a folder can be: "ok" comes only when all is
// well, and never when status tells about a problem.
func TestOverviewIsOnlyOKWhenAllIsWell(t *testing.T) {
	const day = 24 * time.Hour
	now := time.Now()
	jobs := map[string]service.Status{"on": {Installed: true, Running: true}, "off": {Installed: true}, "none": {}, "soon": {Installed: true, Soon: true}}
	folder := func(age time.Duration) state.FolderState {
		return state.FolderState{LastSuccess: now.Add(-age), NoSuccessSince: now.Add(-age), LastAttempt: now.Add(-age)}
	}
	states := map[string]state.FolderState{"new": folder(time.Hour), "old": folder(3*day + time.Minute), "never": {}}
	for jobName, job := range jobs {
		for _, holder := range []string{"", "run", "run" + datadir.Hosted, "check", "backup"} {
			for stateName, f := range states {
				m := newMachine(t)
				m.job.status = job
				m.setFolder(f)
				if holder != "" {
					m.job.takeLock(holder, true)
				}
				o := m.overview(m.app())
				what := jobName + ", " + holder + ", " + stateName
				if want := holder == "run"+datadir.Hosted && stateName == "new" && jobName != "none"; (o.Level == "ok") != want {
					t.Errorf("%s: %s, %q", what, o.Level, o.Headline)
				}
				m.run(t.Context(), "status")
				if o.Level == "ok" && strings.Contains(m.out.String(), "PROBLEM") {
					t.Errorf("%s: ok, but status says\n%s", what, &m.out)
				}
				if stateName == "old" && (!strings.Contains(m.out.String(), "PROBLEM") || len(o.Problems) == 0) {
					t.Errorf("%s: they disagree: %+v\n%s", what, o.Problems, &m.out)
				}
				m.job.release()
			}
		}
	}
}

// A folder with a long interval is not late before status and the mails say so.
func TestOverviewUsesTheLimitOfStatus(t *testing.T) {
	m := newMachine(t)
	m.configure("target: '" + filepath.Join(filepath.Dir(m.folder), "backup") + "'\nfolders: [{path: '" + m.folder + "', every: 7d}]\n")
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	a := m.app()
	for days, want := range map[int]string{5: "ok", 11: "attention"} {
		at := time.Now().AddDate(0, 0, -days)
		m.setFolder(state.FolderState{LastSuccess: at, LastAttempt: at, NoSuccessSince: at})
		o := m.overview(a)
		m.run(t.Context(), "status")
		if says := strings.Contains(m.out.String(), "PROBLEM"); o.Level != want || says != (want != "ok") {
			t.Errorf("%d days: %s, and status: %v", days, o.Level, says)
		}
	}
}

func TestOverviewOfAJobThatDoesNotStart(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	m.job.status = service.Status{Installed: true, Running: true}
	a := m.app()
	now := time.Now()
	a.now = func() time.Time { return now }
	check := func(level, headline string) {
		t.Helper()
		if o := m.overview(a); o.Level != level || o.Service != "starting" || !strings.Contains(o.Headline, headline) {
			t.Errorf("%s, %s: %s", o.Level, o.Service, o.Headline)
		}
	}
	// pass lets the time go, while the window or the tray icon asks.
	pass := func(d time.Duration) {
		for ; d > 0; d -= 10 * time.Second {
			m.overview(a)
			now = now.Add(min(d, 10*time.Second))
		}
	}
	check("working", "is starting")
	pass(startTimeout - time.Second)
	check("working", "is starting")
	now = now.Add(8 * time.Hour) // the computer slept, and so did the job
	check("working", "is starting")
	now = now.Add(-8*time.Hour - 5*time.Minute) // the clock was set back
	check("working", "is starting")
	pass(time.Second)
	check("stopped", "does not start")
	// Another command keeps it waiting, which starts the time over.
	m.job.takeLock("check", true)
	check("working", "is starting")
	m.job.release()
	check("working", "is starting")
	pass(startTimeout)
	check("stopped", "does not start")
}

// status tells the same as the window about what the job found when it started.
func TestStatusTellsWhatTheJobFound(t *testing.T) {
	for name, tc := range map[string]struct {
		found           string
		noShare, noMail bool
		age             time.Duration
		want            string // "" for nothing
	}{
		"rejected":             {found: restic.AuthRejected.String(), age: time.Minute, want: "PROBLEM since ___: the backup storage rejects the login\n  What to do: Check that the account"},
		"rejected, and solved": {found: restic.AuthRejected.String(), age: time.Hour},
		"offline":              {found: restic.Offline.String(), age: time.Minute, want: "  The backup storage could not be reached when Rootcellar started. It keeps trying."},
		"share":                {noShare: true, age: time.Minute, want: "PROBLEM since ___: a network share cannot be opened\n  What to do: "},
		"opened":               {age: time.Minute},
		"mail":                 {noMail: true, want: "Rootcellar runs without the password for the mail server"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			if tc.noMail {
				withMail(m)
				if err := m.program.Secrets("", false).Set(secrets.SMTPPassword, "secret"); err != nil { // that status finds
					t.Fatal(err)
				}
			}
			m.save(nil)
			m.job.status = service.Status{Installed: true, Running: true}
			m.job.found, m.job.noShare, m.job.noMail, m.job.age = tc.found, tc.noShare, tc.noMail, tc.age
			m.job.takeLock("run"+datadir.Hosted, true)
			holder, _ := m.dir.Holder()
			m.want(0, "status", nil, strings.ReplaceAll(tc.want, "___", holder.Since.Local().Format(timeFormat)))
			for _, text := range []string{"PROBLEM", "keeps trying", "runs without"} {
				if tc.want == "" && strings.Contains(m.out.String(), text) {
					t.Errorf("it says %q:\n%s", text, &m.out)
				}
			}
		})
	}
}

// What changes while the system is asked about the job must not give a mix of before and
// after, such as a backup that runs with a lock from before it.
func TestTheLockIsReadBeforeTheState(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	changed := time.Now().Add(-5 * time.Hour)
	m.job.onQuery = func() {
		m.setFolder(state.FolderState{LastSuccess: changed, LastAttempt: changed, NoSuccessSince: changed})
	}
	if o := m.overview(m.app()); !strings.Contains(o.Headline, "5 hours ago") {
		t.Errorf("the window: %s", o.Headline)
	}
	m.save(nil)
	m.want(0, "status", nil, "(5 hours ago)")
}

// A large backup can take hours, so when it began is not when it was done.
func TestHeadlineHasTheAgeOfTheFolder(t *testing.T) {
	m := newMachine(t)
	parent := filepath.Dir(m.folder)
	m.configure("target: sftp://u12345@example.com/backup\nfolders: [{path: '" + m.folder + "'}, {path: '" + parent + "'}]\n")
	ago := func(d time.Duration) time.Time { return time.Now().Add(-d - 10*time.Second) }
	m.save(func(st *state.State) {
		st.Folders[m.folder] = state.FolderState{LastSuccess: ago(9 * time.Hour), LastAttempt: ago(9 * time.Hour), NoSuccessSince: ago(3 * time.Hour)}
		st.Folders[parent] = state.FolderState{LastSuccess: ago(6 * time.Hour), LastAttempt: ago(6 * time.Hour), NoSuccessSince: ago(5 * time.Hour)}
	})
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	o := m.overview(m.app())
	if want := "All folders are backed up, the oldest backup 5 hours ago"; o.Headline != want || !strings.Contains(o.Folders[1].LastBackup, "(5 hours ago)") {
		t.Errorf("%q with %q, want %q", o.Headline, o.Folders[1].LastBackup, want)
	}
}

func TestOverviewTellsWhatStatusTells(t *testing.T) {
	m := newMachine(t)
	m.configure("target: sftp://u12345@example.com/backup\nexclude: ['*.tmp']\n" +
		"folders: [{path: '" + m.folder + "', exclude: [cache]}, {path: '" + filepath.Dir(m.folder) + "'}]\n" +
		"alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n")
	now := time.Now()
	started := now.Add(-time.Hour)
	failed := now.Add(-2 * time.Hour)
	parent := filepath.Dir(m.folder)
	m.save(func(st *state.State) {
		f := st.Folders[m.folder]
		f.LastSuccess, f.NoSuccessSince = failed, failed
		f.LastAttempt, f.Failures = started, state.Failures{Count: 1, At: failed}
		st.Folders[m.folder] = f
		st.Folders[parent] = state.FolderState{LastSuccess: failed, LastAttempt: failed, NoSuccessSince: failed, NoSnapshot: "no",
			FailingFiles: map[string]time.Time{filepath.Join(parent, "locked"): failed}}
		st.MailError = state.MailError{At: failed, Text: "refused"}
	})
	w := progress.Writer{Path: m.dir.Progress(), Now: time.Now}
	w.Update(m.folder, restic.Progress{BytesDone: 25e9, TotalBytes: 100e9, FilesDone: 12, TotalFiles: 50, SecondsLeft: 9})
	traffic, err := json.Marshal(progress.Traffic{At: time.Now(), Connections: 5, Speed: 9.8e6, SpeedKnown: true})
	if err := errors.Join(err, os.WriteFile(m.dir.Traffic(), traffic, 0o600)); err != nil {
		t.Fatal(err)
	}
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	o := m.overview(m.app())
	m.run(t.Context(), "status")
	// A minute may begin between them, but hardly twice.
	status := m.out.String()
	for _, f := range o.Folders {
		if !strings.Contains(status, f.Path+"\n  Last backup: done "+f.LastBackup+"\n  "+f.Began+"\n") {
			t.Errorf("status says something else than %q about %s", f.LastBackup, f.Path)
		}
	}
	p := o.Folders[0].Progress
	if p == nil || p.Percent != 25 || p.Running != "1 hour" || p.Note == "" || !strings.Contains(status, "  "+p.Done+"\n") || !strings.Contains(status, "  "+p.Note+"\n") {
		t.Errorf("progress: %+v", p)
	}
	if p != nil && (p.Network != "9.8 MB/s over 5 connections" || !strings.Contains(status, "  Throughput: 9.8 MB/s\n  Connections: 5\n")) {
		t.Errorf("network: %q", p.Network)
	}
	if f := o.Folders[1]; f.Progress != nil || f.Unread != 1 || f.Next == "" || !strings.Contains(f.Problem, "cannot be read") {
		t.Errorf("the other folder: %+v", f)
	}
	inStatus := strings.NewReplacer("exclude them on the page "+changePage, "exclude them in the configuration", "Leave those out on the page "+changePage, "Exclude those in the configuration")
	for _, problem := range o.Problems {
		if problem.Title == "A mail could not be sent, so you may not have been told about a problem" {
			if !strings.Contains(status, "a mail could not be sent") {
				t.Error("status does not tell about the mail")
			}
		} else if !strings.Contains(strings.ToLower(status), strings.ToLower(problem.Title)) || !strings.Contains(status, inStatus.Replace(problem.Do)) {
			t.Errorf("status does not tell: %+v", problem)
		}
	}
	if len(o.Problems) != 2 {
		t.Errorf("problems: %+v", o.Problems)
	}
	leftOut := strings.Join(o.LeftOut, "\n")
	for _, text := range []string{"*.tmp", "cache", string(m.dir), "shadow copy", "1 file that could not be read"} {
		if !strings.Contains(leftOut, text) {
			t.Errorf("%q is left out in secret:\n%s", text, leftOut)
		}
	}
	if restic.KnowsCloudFiles && !strings.Contains(leftOut, "only in the cloud") {
		t.Errorf("nothing about the cloud:\n%s", leftOut)
	}
	if strings.Count(leftOut, "these rules") != 2 {
		t.Errorf("our own rule is shown as one of the person:\n%s", leftOut)
	}
}

// What it must not do is also in untouchable and failingWriter.
func TestOverviewChangesNothingAndIsCheap(t *testing.T) {
	m := newMachine(t)
	m.configure("target: sftp://u12345@example.com/backup\nfolders: [{path: '" + m.folder + "'}]\n" +
		"alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n")
	m.save(func(st *state.State) {
		st.Problems = map[string]state.Problem{engine.AccessProblem: {Since: time.Now(), Kind: restic.NoFullAccess.String()}}
	})
	files := func() map[string]string {
		all := map[string]string{}
		err := filepath.WalkDir(string(m.dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err == nil && !d.IsDir() {
				b, _ := os.ReadFile(path)
				all[path] = info.ModTime().String() + string(b)
			} else {
				all[path] = info.ModTime().String()
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	before := files()
	a := m.app()
	now := time.Now()
	a.now = func() time.Time { return now }
	for range 10 {
		m.overview(a)
		now = now.Add(2 * time.Second)
	}
	if m.job.queries != 2 {
		t.Errorf("the system was asked %d times in 20 seconds", m.job.queries)
	}
	if after := files(); !reflect.DeepEqual(before, after) {
		t.Errorf("the data folder was changed:\n%v\n%v", before, after)
	}
	// Once, it only looks if this program can install. On Windows, it knows that without.
	if len(m.job.did) > 1 || len(m.job.did) == 1 && m.job.did[0] != "check" {
		t.Errorf("did %q", m.job.did)
	}
	// What changes the lock may also have changed the job.
	m.job.takeLock("run"+datadir.Hosted, true)
	m.job.queries = 0
	if o := m.overview(a); o.Service != "running" || m.job.queries != 1 {
		t.Errorf("%s, asked %d times", o.Service, m.job.queries)
	}
}

func TestOverviewSeesChanges(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	a := m.app()
	now := time.Now()
	a.now = func() time.Time { return now }
	target := "target: '" + filepath.Join(filepath.Dir(m.folder), "backup") + "'\n"
	if o := m.overview(a); o.Level != "ok" {
		t.Errorf("%+v", o)
	}
	m.configure(target + "folders: [{path: '" + m.folder + "'}, {path: '" + m.folder + "2'}]\n")
	if o := m.overview(a); o.Level != "attention" || len(o.Folders) != 2 || o.Problems[0].Fix != "restart" {
		t.Errorf("a new folder: %+v", o)
	}
	m.configure("nonsense")
	if o := m.overview(a); o.Setup != "broken" {
		t.Errorf("broken: %+v", o)
	}
	m.configure(target + "# the same\nfolders: [{path: '" + m.folder + "'}]\n")
	if o := m.overview(a); o.Level != "ok" {
		t.Errorf("a comment: %+v", o)
	}
}

// A disk or server that does not answer keeps the check of the settings waiting, but nobody
// who looks.
func TestOverviewDoesNotWaitForTheNetwork(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	a := m.app()
	text, err := os.ReadFile(m.dir.Config())
	home, homeErr := m.dir.Home()
	if err := errors.Join(err, homeErr); err != nil {
		t.Fatal(err)
	}
	a.setup = &loadedSetup{text: text, home: home, checked: make(chan struct{})} // for ever
	for _, limit := range []time.Duration{5 * checkPatience, checkPatience / 2} {
		began := time.Now()
		if o := m.overview(a); o.Level != "ok" || len(o.Folders) != 1 {
			t.Errorf("%+v", o)
		}
		if took := time.Since(began); took > limit {
			t.Errorf("it took %v", took)
		}
	}
	m.configure("nonsense") // which is seen without the disks
	if o := m.overview(a); o.Setup != "broken" {
		t.Errorf("%+v", o)
	}
}

// While the settings are checked again, the last result counts, whichever it was.
func TestOverviewKeepsTheResultWhileItChecksAgain(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	a := m.app()
	now := time.Now()
	a.now = func() time.Time { return now }
	m.overview(a)
	for _, tc := range []struct {
		err   error
		level string
		age   time.Duration
	}{{errors.New("they overlap"), "attention", checkAgain}, {nil, "ok", checkGoodAgain}} {
		<-a.setup.checked
		old := a.setup
		old.err = tc.err
		now = old.at.Add(tc.age - time.Second)
		if o := m.overview(a); o.Level != tc.level || a.checking != nil {
			t.Errorf("before: %s, checking: %v", o.Level, a.checking != nil)
		}
		next := *old
		next.at, next.checked = now, make(chan struct{}) // which takes long
		a.checking = &next
		now = now.Add(2 * time.Second)
		began := time.Now()
		if o := m.overview(a); o.Level != tc.level || a.setup != old || time.Since(began) > checkPatience/2 {
			t.Errorf("while it is checked: %s, after %v", o.Level, time.Since(began))
		}
		next.err = nil
		close(next.checked)
		if o := m.overview(a); o.Level != "ok" || a.setup != &next || a.checking != nil {
			t.Errorf("after: %s", o.Level)
		}
		now = now.Add(tc.age)
		if tc.err == nil {
			now = now.Add(time.Second)
			if m.overview(a); a.setup == &next && a.checking == nil {
				t.Error("good settings are not checked again")
			}
		}
	}
}

// Who made the setup takes Windows long to find out.
func TestOverviewKeepsTheHome(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	if err := os.Remove(m.dir.HomeFile()); err != nil {
		t.Fatal(err)
	}
	a := m.app()
	m.overview(a)
	a.home = filepath.Join(filepath.Dir(m.folder), "kept")
	m.overview(a)
	if a.setup.home != a.home {
		t.Errorf("it looked for the home folder again, and found %s", a.setup.home)
	}
	anna := filepath.Join(filepath.Dir(m.folder), "anna")
	if err := m.dir.SetHome(anna); err != nil {
		t.Fatal(err)
	}
	if m.overview(a); a.setup.home != anna {
		t.Errorf("the saved one is %s, but it uses %s", anna, a.setup.home)
	}
}

// Two at a time must not take each other for the running copy, whose name stays in the file
// when it has ended.
func TestOverviewAtTheSameTime(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	m.job.status = service.Status{Installed: true}
	m.job.takeLock("run"+datadir.Hosted, true)
	text, err := os.ReadFile(filepath.Join(string(m.dir), "lock"))
	m.job.release()
	if err != nil {
		t.Skip(err) // Windows does not let others read it
	}
	if err := os.WriteFile(filepath.Join(string(m.dir), "lock"), text, 0o600); err != nil {
		t.Fatal(err)
	}
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			for range 500 {
				if holder, held := m.dir.Holder(); held {
					t.Errorf("%+v seems to run", holder)
					return
				}
			}
		})
	}
	all.Wait()
}

func TestNextTime(t *testing.T) {
	now := time.Date(2026, 12, 30, 17, 49, 3, 0, time.Local)
	for want, d := range map[string]time.Duration{
		"soon": 0, "today at 23:49": 6 * time.Hour, "tomorrow at 00:49": 7 * time.Hour, "1 January 2027 at 17:49": 48 * time.Hour,
	} {
		if got := nextTime(now.Add(d), now); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func code(err error) string {
	if known := (*AppError)(nil); errors.As(err, &known) {
		return known.Code
	} else if err != nil {
		return err.Error()
	}
	return ""
}

func TestBackUpNow(t *testing.T) {
	const hosted = "run" + datadir.Hosted
	for name, tc := range map[string]struct {
		holder, folder string
		old            bool
		found          string
		want           string
		asked          bool
	}{
		"all":            {holder: hosted, asked: true},
		"one":            {holder: hosted, folder: "docs", asked: true},
		"window":         {holder: "run", asked: true},
		"another folder": {holder: hosted, folder: "else", want: "no-folder"},
		"nothing runs":   {want: "not-running"},
		"busy":           {holder: "check", want: "busy"},
		"older settings": {holder: hosted, old: true, want: "older"},
		"cannot start":   {holder: hosted, found: restic.CannotStart.String(), want: "waits", asked: true},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.job.found = tc.found
			if tc.holder != "" {
				m.job.takeLock(tc.holder, !tc.old)
			}
			a := m.app()
			folder := tc.folder
			if folder != "" {
				folder = filepath.Join(filepath.Dir(m.folder), folder)
			}
			err := a.BackUpNow(t.Context(), folder)
			if got := code(err); got != tc.want {
				t.Errorf("%q, want %q", got, tc.want)
			}
			if o := m.overview(a); o.Folders[0].Asked != tc.asked {
				t.Errorf("asked: %v", o.Folders[0].Asked)
			}
			want := []string(nil)
			if tc.asked {
				want = []string{m.folder}
			}
			if got := m.dir.TakeRequests([]string{m.folder}, nil).Backups; !slices.Equal(got, want) {
				t.Errorf("requests for %q", got)
			}
		})
	}
	m := newMachine(t)
	os.Remove(m.dir.Config())
	if got := code(m.app().BackUpNow(t.Context(), "")); got != "not-set-up" {
		t.Error(got)
	}
}

// A restart never leaves the backups stopped because of an error that came too late, and a
// backup that was only asked for goes on.
func TestAppRestart(t *testing.T) {
	const stopped = "stop while run has the lock"
	on := service.Status{Installed: true, Running: true}
	recent := time.Now().Add(-time.Hour)
	for name, tc := range map[string]struct {
		job      service.Status
		holder   string
		fails    map[string]error
		anyway   bool // it stops all the same
		runs     bool // a backup
		did      []string
		code     string
		asked    bool
		settings string // that somebody has written since
	}{
		"bad settings":             {job: on, holder: "run" + datadir.Hosted, settings: "folders: nonsense\n", code: "not-restarted"},
		"runs":                     {job: on, holder: "run" + datadir.Hosted, did: []string{stopped, "start"}},
		"a backup runs":            {job: on, holder: "run" + datadir.Hosted, runs: true, did: []string{stopped, "start"}, asked: true},
		"stopped with an error":    {job: on, holder: "run" + datadir.Hosted, fails: map[string]error{"stop": errors.New("no stop")}, anyway: true, did: []string{stopped, "start"}},
		"cannot stop":              {job: on, holder: "run" + datadir.Hosted, fails: map[string]error{"stop": errors.New("no stop")}, did: []string{stopped}, code: "no stop"},
		"cannot start":             {job: on, holder: "run" + datadir.Hosted, fails: map[string]error{"start": errors.New("no start")}, did: []string{stopped, "start"}, code: "not-started"},
		"runs in a window":         {job: on, holder: "run", code: "window"},
		"not installed":            {code: "not-installed"},
		"the job of another setup": {job: service.Status{Installed: true, DataDir: "/other"}, code: "other-setup"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.save(nil)
			if tc.runs {
				m.setFolder(state.FolderState{LastSuccess: recent, NoSuccessSince: recent, LastAttempt: time.Now().Add(-time.Minute)})
			}
			m.job.status, m.job.fails, m.job.stopsAnyway = tc.job, tc.fails, tc.anyway
			if tc.holder != "" {
				m.job.takeLock(tc.holder, true)
			}
			if tc.settings != "" {
				m.configure(tc.settings)
			}
			if got := code(m.app().Restart(t.Context())); got != tc.code {
				t.Errorf("%q, want %q", got, tc.code)
			}
			if !slices.Equal(m.job.did, tc.did) {
				t.Errorf("did %q", m.job.did)
			}
			if got := m.dir.BackupRequested(m.folder); got != tc.asked {
				t.Errorf("asked for the backup again: %v", got)
			}
		})
	}
}

func TestAppStartStop(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	a := m.app()
	want := func(err error, what string) {
		t.Helper()
		if got := code(err); got != what {
			t.Errorf("%q, want %q", got, what)
		}
	}
	want(a.Start(t.Context()), "not-installed")
	want(a.Stop(t.Context()), "not-installed")
	m.job.status = service.Status{Installed: true, DataDir: t.TempDir()}
	want(a.Start(t.Context()), "other-setup") // whose job it must leave alone
	want(a.Stop(t.Context()), "other-setup")
	m.job.status = service.Status{Installed: true}
	m.job.takeLock("run", true)
	want(a.Start(t.Context()), "window")
	m.job.release()
	if len(m.job.did) > 0 {
		t.Errorf("did %q", m.job.did)
	}
	if o := m.overview(a); o.Level != "stopped" || o.Problems[0].Fix != "start" {
		t.Errorf("%+v", o)
	}
	want(a.Start(t.Context()), "")
	if o := m.overview(a); o.Level != "ok" {
		t.Errorf("after the start: %+v", o)
	}
	want(a.Stop(t.Context()), "")
	if o := m.overview(a); o.Level != "stopped" { // and not what was known before
		t.Errorf("after the stop: %+v", o)
	}
}
