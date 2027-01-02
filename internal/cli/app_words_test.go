// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

func setOnMac(t *testing.T, on bool) {
	was := onMac
	onMac = on
	t.Cleanup(func() { onMac = was })
}

const (
	oldVersion = "v0.0.0-20270101033000-abcdef123456"
	newVersion = "v0.0.0-20270102033000-123456abcdef"
)

// withTool puts a command with this version beside the app.
func (m *machine) withTool(a *App, version string) *App {
	m.t.Helper()
	a.tool = filepath.Join(m.t.TempDir(), "My programs", "rootcellar")
	if err := errors.Join(os.MkdirAll(filepath.Dir(a.tool), 0o700), os.WriteFile(a.tool, nil, 0o700)); err != nil {
		m.t.Fatal(err)
	}
	a.program.tool = a.tool
	a.versionOf = func(program string) string {
		if program != a.tool {
			m.t.Errorf("the version of %s", program)
		}
		return version
	}
	return a
}

// The window tells when another version makes the backups than the one that it would install.
func TestOverviewTellsTheVersions(t *testing.T) {
	setOnWindows(t, false)
	const hosted = "run" + datadir.Hosted
	on := service.Status{Installed: true, Running: true}
	for name, tc := range map[string]struct {
		job       service.Status
		holder    string
		runs, own string
		starting  bool
		cannot    bool // install, as on a Mac without the app
		problem   string
		fix, do   string
		note      string
	}{
		"the same":              {job: on, holder: hosted, runs: newVersion, own: newVersion},
		"older":                 {job: on, holder: hosted, runs: oldVersion, own: newVersion, problem: "older-version", fix: "update", do: "Press Update…"},
		"older, with changes":   {job: on, holder: hosted, runs: oldVersion + "+dirty", own: newVersion, problem: "older-version", fix: "update", do: "the version of 1 January 2027"},
		"numbers":               {job: on, holder: hosted, runs: "v0.1.9", own: "v0.1.42", problem: "older-version", fix: "update", do: "It is version 0.1.9, and this window belongs to version 0.1.42."},
		"too old to tell":       {job: on, holder: hosted, own: newVersion, problem: "older-version", fix: "update", do: "so old that it cannot tell"},
		"too old, own unknown":  {job: on, holder: hosted, problem: "older-version", fix: "update"},
		"starting":              {job: on, holder: hosted, own: newVersion, starting: true},
		"own not known":         {job: on, holder: hosted, runs: oldVersion},
		"newer":                 {job: on, holder: hosted, runs: newVersion, own: oldVersion, note: "A newer version of Rootcellar makes your backups."},
		"newer, and named":      {job: service.Status{Installed: true, Running: true, App: "/Applications/Rootcellar.app"}, holder: hosted, runs: newVersion, own: oldVersion, note: "open /Applications/Rootcellar.app instead"},
		"cannot be compared":    {job: on, holder: hosted, runs: "odd", own: newVersion, note: "Another version of Rootcellar makes your backups: odd."},
		"older than a release":  {job: on, holder: hosted, runs: newVersion, own: "v0.2.0", problem: "older-version", fix: "update", do: "this window belongs to version 0.2.0"},
		"newer than a release":  {job: on, holder: hosted, runs: "v0.2.1-0.20270102033000-123456abcdef", own: "v0.2.0", note: "A newer version of Rootcellar makes your backups."},
		"older, cannot install": {job: on, holder: hosted, runs: oldVersion, own: newVersion, cannot: true, problem: "older-version", do: " install"},
		"older, in a window":    {holder: "run", runs: oldVersion, own: newVersion, problem: "window", note: "older version than this one"},
		"older, without a job":  {holder: hosted, runs: oldVersion, own: newVersion, problem: "not-installed"},
		"nothing runs":          {job: service.Status{Installed: true}, runs: oldVersion, own: newVersion, problem: "stopped", fix: "start"},
		"another command":       {job: on, holder: "check", runs: oldVersion, own: newVersion, note: "busy"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.save(nil)
			m.job.status, m.job.version = tc.job, tc.runs
			if tc.cannot {
				m.job.fails = map[string]error{"check": errors.New("not the app")}
			}
			if tc.starting {
				lock, err := m.dir.Lock(tc.holder)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { lock.Unlock() })
			} else if tc.holder != "" {
				m.job.takeLock(tc.holder, true)
			}
			o := m.overview(m.withTool(m.app(), tc.own))
			code, fix, do := "", "", ""
			if len(o.Problems) > 0 {
				code, fix, do = o.Problems[0].Code, o.Problems[0].Fix, o.Problems[0].Do
			}
			if code != tc.problem || fix != tc.fix || !strings.Contains(do, tc.do) || len(o.Problems) > 1 {
				t.Errorf("%+v", o.Problems)
			}
			if has := slices.ContainsFunc(o.Notes, func(n Note) bool {
				return n.Code != "no-mail" && (tc.note == "" || strings.Contains(n.Text, tc.note))
			}); has != (tc.note != "") {
				t.Errorf("%+v", o.Notes)
			}
			if code == "older-version" && (o.Level != "attention" || len(o.Causes) != 1) {
				t.Errorf("%+v", o)
			}
		})
	}
}

// The page asks every two seconds, and the program is large.
func TestVersionIsReadOnce(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	a, n := m.withTool(m.app(), newVersion), 0
	a.versionOf = func(string) string { n++; return newVersion }
	m.job.status, m.job.version = service.Status{Installed: true, Running: true}, newVersion
	m.job.takeLock("run"+datadir.Hosted, true)
	for range 3 {
		m.overview(a)
	}
	if n != 1 {
		t.Errorf("read %d times", n)
	}
	if err := os.WriteFile(a.tool, []byte("a new one"), 0o700); err != nil {
		t.Fatal(err)
	}
	if m.overview(a); n != 2 {
		t.Errorf("read %d times after it was replaced", n)
	}
}

// After the update, the job runs the new version, and a backup that was stopped goes on.
func TestUpdate(t *testing.T) {
	for _, windows := range []bool{false, true} {
		setOnWindows(t, windows)
		m := newMachine(t)
		recent := time.Now().Add(-time.Hour)
		m.setFolder(state.FolderState{LastSuccess: recent, NoSuccessSince: recent, LastAttempt: time.Now().Add(-time.Minute)})
		a := m.app()
		if windows {
			m.elevated(a, nil)
		}
		m.withTool(a, newVersion)
		m.job.status, m.job.version, m.job.placed = service.Status{Installed: true, Running: true}, oldVersion, newVersion
		m.job.takeLock("run"+datadir.Hosted, true)
		if o := m.overview(a); !slices.ContainsFunc(o.Problems, func(p Problem) bool { return p.Fix == "update" }) {
			t.Fatalf("on Windows %v: %+v", windows, o.Problems)
		}
		if got, err := a.Install(t.Context()); err != nil || got.State != "opened" {
			t.Fatalf("on Windows %v: %+v, %v", windows, got, err)
		}
		if holder, held := m.dir.Holder(); !held || holder.Version != newVersion {
			t.Errorf("on Windows %v, this runs: %+v", windows, holder)
		}
		if !m.dir.BackupRequested(m.folder) {
			t.Errorf("on Windows %v, the backup does not go on", windows)
		}
		if o := m.overview(a); len(o.Problems) > 0 {
			t.Errorf("on Windows %v, after it: %+v", windows, o.Problems)
		}
	}
}

// bare is a command that is not written as it works on this computer.
var bare = regexp.MustCompile(`(^|["“\s])rootcellar [a-z]`)

// noBare checks that what o tells can be done by somebody whose terminal does not know the
// command, and that each button that a text names is there.
func noBare(t *testing.T, o Overview) {
	t.Helper()
	texts := []string{o.Headline}
	fixes := map[string]string{"Press Restart": "restart", "press Restart": "restart", "Press Update…": "update", "Press Give access": "access"}
	for _, p := range o.Problems {
		texts = append(texts, p.Title, p.Do, p.Details)
		for text, fix := range fixes {
			if strings.Contains(p.Do, text) && p.Fix != fix {
				t.Errorf("%s: no button for %q", p.Code, p.Do)
			}
		}
	}
	for _, n := range o.Notes {
		texts = append(texts, n.Text)
	}
	for _, text := range append(texts, o.LeftOut...) {
		if bare.MatchString(text) {
			t.Errorf("it says %q", text)
		}
		if strings.Contains(strings.ToLower(text), "exclude th") && !strings.Contains(text, changePage) {
			t.Errorf("it names the file, and not the page: %q", text)
		}
	}
}

// Each kind of problem and note, in each way that Rootcellar can run.
func TestWindowNeverTellsABareCommand(t *testing.T) {
	kinds := map[string]bool{}
	for k := range 100 {
		kinds[restic.Kind(k).String()] = true
	}
	if len(kinds) < 20 {
		t.Fatalf("only the kinds %v", kinds)
	}
	now := time.Now()
	long := now.Add(-100 * 24 * time.Hour)
	failed := func(kind string) state.Operation {
		return state.Operation{NoSuccessSince: long, Failures: state.Failures{Count: 1, At: long, Kind: kind, Text: `it says "rootcellar check"`}}
	}
	many := map[string]time.Time{}
	for i := range 50 {
		many[fmt.Sprintf("/data/%d", i)] = long
	}
	on := service.Status{Installed: true, Running: true}
	const hosted = "run" + datadir.Hosted
	for _, mac := range []bool{false, true} {
		for name, tc := range map[string]struct {
			job    service.Status
			holder string
			old    bool
			fails  map[string]error
		}{
			"runs":       {job: on, holder: hosted},
			"older":      {job: on, holder: hosted, old: true},
			"stopped":    {job: service.Status{Installed: true}},
			"missing":    {},
			"orphan":     {holder: hosted},
			"in window":  {holder: "run", old: true},
			"other job":  {job: service.Status{Installed: true, DataDir: "/other"}},
			"busy":       {job: on, holder: "check"},
			"not known":  {fails: map[string]error{"query": errors.New(`it cannot be read. "rootcellar uninstall" removes it`)}},
			"not by app": {fails: map[string]error{"check": errors.New("not the app")}},
		} {
			t.Run(fmt.Sprintf("%s, on a Mac %v", name, mac), func(t *testing.T) {
				setOnMac(t, mac)
				setOnWindows(t, false)
				m := newMachine(t)
				folder := m.withPhotos()
				withAlert := "cloud_files: true\nalert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n"
				m.configure(m.text() + withAlert)
				m.report(photos.Report{Total: 2, Saved: 1, Failed: 1})
				m.job.status, m.job.fails, m.job.version, m.job.noMail = tc.job, tc.fails, oldVersion, true
				if tc.holder != "" {
					m.job.takeLock(tc.holder, !tc.old)
				}
				a := m.withTool(m.app(), newVersion)
				seen := map[string]bool{}
				for kind := range kinds {
					m.save(func(st *state.State) {
						st.CleanupPaused = true
						st.MailError = state.MailError{At: now, Text: `run "rootcellar test-mail"`}
						f := st.Folders[m.folder]
						f.FailingFiles, f.NoSnapshot = many, "no"
						st.Folders[m.folder] = f
						st.Folders[folder] = state.FolderState{FailingFiles: many, LastSuccess: long, NoSuccessSince: long}
						st.Check, st.Prune, st.Forget, st.Trial = failed(kind), failed(kind), failed(kind), failed(kind)
						st.Problems = map[string]state.Problem{}
						for _, key := range []string{engine.TargetProblem, engine.RepositoryProblem, engine.AccessProblem, engine.StartProblem, engine.FolderProblem + m.folder, engine.FolderProblem + folder} {
							st.Problems[key] = state.Problem{Since: long, Kind: kind, Text: `run "rootcellar setup" first`}
						}
					})
					o := m.overview(a)
					noBare(t, o)
					for _, p := range o.Problems {
						seen[p.Code] = true
					}
				}
				for kind := range kinds {
					if !seen[kind] {
						t.Errorf("no problem %s", kind)
					}
				}
			})
		}
	}
	m := newMachine(t)
	for name, prepare := range map[string]func(){
		"settings": func() { m.configure("folders: nonsense\n") },
		"state":    func() { os.WriteFile(m.dir.State(), []byte("{"), 0o600) },
		"newer":    func() { os.WriteFile(m.dir.State(), []byte(`{"Version": 99}`), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			m = newMachine(t)
			m.save(nil)
			prepare()
			noBare(t, m.overview(m.withTool(m.app(), newVersion)))
		})
	}
}

func TestTodoInTheWindow(t *testing.T) {
	setOnMac(t, true)
	setOnWindows(t, false)
	m := newMachine(t)
	m.job.status = service.Status{Installed: true, Running: true}
	m.job.version = oldVersion
	m.job.takeLock("run"+datadir.Hosted, true)
	a := m.app()
	a.tool = "/Applications/Rootcellar.app/Contents/MacOS/rootcellar"
	a.versionOf = func(string) string { return "" }
	command := "“" + a.tool + " %s --data-dir " + quoted(string(m.dir)) + "”"
	for kind, tc := range map[restic.Kind]struct{ fix, do string }{
		restic.Damaged:          {"", fmt.Sprintf(command, "check")},
		restic.HostKeyChanged:   {"", fmt.Sprintf(command, "trust-server")},
		restic.WrongPassword:    {"", fmt.Sprintf(command, "setup --join")},
		restic.SourceUnreadable: {"restart", "turn it on for Rootcellar. Then press Restart."},
		restic.PhotosRefused:    {"restart", "To ask now, press Back up now. Then press Restart."},
		restic.SourceMissing:    {"", "press " + changePage},
		restic.SourceExcluded:   {"", "Press " + changePage},
	} {
		m.save(func(st *state.State) {
			st.Problems = map[string]state.Problem{engine.FolderProblem + m.folder: {Since: time.Now(), Kind: kind.String(), Text: "no"}}
		})
		if p := m.overview(a).Problems; len(p) != 1 || p[0].Fix != tc.fix || !strings.Contains(p[0].Do, tc.do) {
			t.Errorf("%v: %+v", kind, p)
		}
	}
}

// The window has a switch for the files in the cloud, and says what status does about them.
func TestCloudFilesInTheWindow(t *testing.T) {
	setOnMac(t, false) // the advice is about the service on Windows
	m := newMachine(t)
	m.job.status = service.Status{Installed: true, Running: true}
	m.setFolder(state.FolderState{FailingFiles: map[string]time.Time{filepath.Join(m.folder, "online"): time.Now()}, Unreadable: 1500})
	plain := m.text()
	for _, on := range []bool{true, false} {
		m.configure(fmt.Sprintf("%scloud_files: %v\n", plain, on))
		o := m.overview(m.app())
		do := ""
		for _, p := range o.Problems {
			do += p.Do
		}
		if told := strings.Contains(do, `Turn off "Back them up too" on the page `+changePage+" to exclude them, or let"); told != (on && restic.KnowsCloudFiles) || strings.Contains(do, "cloud_files") {
			t.Errorf("on %v: %q", on, do)
		}
		if !slices.ContainsFunc(o.LeftOut, func(text string) bool { return strings.Contains(text, "1500 files that could not be read") }) || o.Folders[0].Unread != 1500 {
			t.Errorf("%q, %+v", o.LeftOut, o.Folders)
		}
		// Without a switch for it, as on Linux, there is nothing to tell.
		note := slices.ContainsFunc(o.Notes, func(n Note) bool {
			return n.Code == "cloud-files" && strings.HasPrefix(n.Text, "Files that are only in the cloud") && strings.Contains(n.Text, `turn off "Back them up too" on the page `)
		})
		left := slices.ContainsFunc(o.LeftOut, func(text string) bool { return strings.Contains(text, `turn on "Back them up too" on the page `) })
		if note != (on && restic.KnowsCloudFiles) || left != (!on && restic.KnowsCloudFiles) {
			t.Errorf("on %v: %+v, %q", on, o.Notes, o.LeftOut)
		}
		for _, text := range append(o.LeftOut, fmt.Sprint(o.Notes)) {
			if strings.Contains(text, "cloud_files") || (strings.Contains(text, "only in the cloud") || strings.Contains(text, "cloud-files")) && !strings.Contains(text, "there must be room for all of them") {
				t.Errorf("on %v: %q", on, text)
			}
		}
	}
}

// What a button says when it fails is for the window too.
func TestErrorsInTheWindow(t *testing.T) {
	setOnWindows(t, false)
	m := newMachine(t)
	m.save(nil)
	a := m.withTool(m.app(), newVersion)
	m.job.status = service.Status{Installed: true}
	m.job.fails = map[string]error{"start": errors.New(`Rootcellar is not allowed. Turn it on. Then run "rootcellar start"`)}
	for name, do := range map[string]func() error{
		"start":   func() error { return a.Start(t.Context()) },
		"restart": func() error { return a.Restart(t.Context()) },
		"install": func() error { _, err := a.Install(t.Context()); return err },
	} {
		e := Explain(do())
		if bare.MatchString(e.Text+" "+e.Do) || !strings.Contains(e.Text, "Then press Start") {
			t.Errorf("%s: %+v", name, e)
		}
	}
	err := error(&restic.Error{Kind: restic.WrongPassword, Message: "no"})
	if a.shown(&err); bare.MatchString(Explain(err).Do) || !strings.Contains(Explain(err).Do, "My programs") {
		t.Errorf("%+v", Explain(err))
	}
	err = &datadir.HeldError{Command: "check"}
	if a.shown(&err); !strings.Contains(err.Error(), `("check")`) {
		t.Error(err)
	}
	err = context.Canceled
	if a.shown(&err); err != context.Canceled {
		t.Error(err)
	}
	if !strings.Contains(alert.Advice(&restic.Error{Kind: restic.WrongPassword}), `"rootcellar setup --join"`) {
		t.Error("the command line says something else than before")
	}
}
