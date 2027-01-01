// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

// Overview is how the backups are, as status tells it. Its texts are for the person.
type Overview struct {
	Setup    string    `json:"setup"`    // "none", "unfinished", "done", "broken"
	Level    string    `json:"level"`    // "ok", "working", "attention", "stopped", "unknown"
	Headline string    `json:"headline"` // one line
	Service  string    `json:"service"`  // "running", "starting", "stopped", "missing", "window", "unknown"
	Folders  []Folder  `json:"folders"`
	Problems []Problem `json:"problems"`
	LeftOut  []string  `json:"leftOut"` // what is not backed up
	Notes    []string  `json:"notes"`   // what is good to know, but not wrong
	Command  string    `json:"command"` // what to type in a terminal in place of rootcellar

	// Causes has a name for each thing that is wrong and does not go away by itself. It is
	// the same for as long as that is wrong.
	Causes []string `json:"-"`
}

// Folder is one folder that is backed up.
type Folder struct {
	Path       string    `json:"path"`
	LastBackup string    `json:"lastBackup"` // when, or "never"
	Next       string    `json:"next"`       // when; "" if that is not known, or a backup runs
	Asked      bool      `json:"asked"`      // a person has asked for a backup, which has not been seen yet
	Progress   *Progress `json:"progress"`   // of the backup that runs, or nil
	Problem    string    `json:"problem"`    // the title of the first one, or ""
	Unread     int       `json:"unread"`     // how many files could not be read
}

// Progress is how far a backup is. What is not known is "".
type Progress struct {
	Percent int    `json:"percent"` // -1 if not known
	Done    string `json:"done"`
	Left    string `json:"left"` // time
	Speed   string `json:"speed"`
	Running string `json:"running"` // for how long
	Note    string `json:"note"`
}

// Problem is something that is wrong now.
type Problem struct {
	Title   string `json:"title"`
	Do      string `json:"do"`      // what the person can do
	Since   string `json:"since"`   // or ""
	Folder  string `json:"folder"`  // the path, if it is about one
	Details string `json:"details"` // the technical message, or the files
	Service bool   `json:"service"` // it is about how Rootcellar runs, and not about the backups
	Fix     string `json:"fix"`     // what solves it: "start", "restart" or ""
}

// Overview looks at the files that the running copy keeps, and asks the system about the
// background job now and then. It starts no restic, reads no secrets, changes nothing and
// waits for no network, so it can be called all the time.
func (a *App) Overview(ctx context.Context) (Overview, error) {
	if err := ctx.Err(); err != nil {
		return Overview{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.call(ctx)
	if err != nil {
		return Overview{}, err
	}
	l := &look{App: a, c: c, now: a.now().Round(0)}
	l.look()
	l.decide()
	return l.out, nil
}

// look is one Overview while it is made.
type look struct {
	*App
	c   *call
	now time.Time
	out Overview

	// What decide needs to know.
	nothingRuns  bool     // no backups are made by itself
	notKnown     bool     // something that matters could not be found out
	busy         []string // what goes on, most important first
	oldest       time.Time
	first        string // a folder that has no backup yet
	serviceTitle string // what is wrong with how Rootcellar runs
}

// decide sets Level and Headline. Several things can be true at once, and this is their
// order. What is wrong comes before what goes on, and "ok" is only what is left when
// everything was looked at:
//
//  1. stopped: no backups are made by itself, whatever else is true.
//  2. attention: something is wrong that a person should look at. Backups may go on.
//  3. unknown: nothing wrong is seen, but not everything could be looked at.
//  4. working: a backup runs, Rootcellar is starting, or a folder waits for its first.
//  5. ok: the background job runs, and every folder has a backup that is new enough.
func (l *look) decide() {
	o := &l.out
	switch {
	case l.nothingRuns:
		o.Level, o.Headline = "stopped", cmp.Or(l.serviceTitle, "No backups are made")
	case len(o.Problems) == 1:
		o.Level, o.Headline = "attention", shortTitle(o.Problems[0])
	case len(o.Problems) > 1:
		o.Level, o.Headline = "attention", fmt.Sprintf("%d problems need attention", len(o.Problems))
	case l.notKnown:
		o.Level, o.Headline = "unknown", "Rootcellar cannot tell how your backups are"
	case len(l.busy) > 0:
		o.Level, o.Headline = "working", l.busy[0]
	case l.first != "":
		o.Level, o.Headline = "working", fmt.Sprintf(`"%s" waits for its first backup`, baseName(l.first))
	case o.Setup == "done" && o.Service == "running" && len(o.Folders) > 0 && ago(l.oldest, l.now) != "":
		o.Level, o.Headline = "ok", "Last backup "+ago(l.oldest, l.now)
		if len(o.Folders) > 1 {
			o.Headline = "All folders are backed up, the oldest backup " + ago(l.oldest, l.now)
		}
	default: // which should not be possible
		o.Level, o.Headline = "unknown", "Rootcellar cannot tell how your backups are"
	}
}

// shortTitle has only the name of the folder, as a headline has little room.
func shortTitle(p Problem) string {
	if p.Folder == "" {
		return p.Title
	}
	return strings.Replace(p.Title, `"`+alert.Clean(p.Folder)+`"`, `"`+baseName(p.Folder)+`"`, 1)
}

// baseName is the name of a folder for a headline.
func baseName(path string) string {
	if filepath.Dir(path) != path {
		path = filepath.Base(path)
	}
	return alert.Clean(path)
}

// wrong adds a problem. cause is as in alert.Issue, or "" if it may go away by itself.
func (l *look) wrong(p Problem, cause string) {
	l.out.Problems = append(l.out.Problems, p)
	if cause != "" {
		l.out.Causes = append(l.out.Causes, cause)
	}
}

// service adds what is wrong with how Rootcellar runs.
func (l *look) service(cause, title, do, fix string) {
	l.serviceTitle = title
	l.wrong(Problem{Title: title, Do: do, Service: true, Fix: fix}, cause)
}

func (l *look) look() {
	// Lists, and not null, for the page.
	l.out = Overview{Setup: "done", Service: "unknown", Folders: []Folder{}, Problems: []Problem{}, LeftOut: []string{}, Notes: []string{}, Command: l.commandName()}
	setup, err := l.load(l.c, l.now)
	if errors.Is(err, errNotSetUp) {
		l.notSetUp("none", "Rootcellar is not set up yet")
		return
	}
	b := l.background(l.c)
	if err != nil {
		l.cannotRead(b, err, "The settings cannot be used", "The message tells what to correct.")
		return
	}
	s := *setup.session
	s.call = l.c
	s.state, err = state.Load(l.c.dir.State())
	switch {
	case errors.Is(err, state.ErrNewer):
		l.cannotRead(b, err, "Another version of Rootcellar was used here", "Install the newest version. Your backups are not affected.")
		return
	case err != nil:
		l.cannotRead(b, err, "Rootcellar cannot read what it knows about your backups",
			"Your backups are not affected. This command sets it right, and asks for your recovery code: "+l.command(l.c, "setup --join"))
		return
	case !s.state.RecoveryConfirmed:
		l.notSetUp("unfinished", "The setup is not finished")
		return
	}
	l.running(&s, b)
	l.backups(&s, setup, b)
}

func (l *look) notSetUp(setup, headline string) {
	l.out.Setup, l.out.Service = setup, "missing"
	l.nothingRuns, l.serviceTitle = true, headline
	l.out.Causes = []string{"setup " + setup}
}

// cannotRead is for when the files do not tell how the backups are.
func (l *look) cannotRead(b background, err error, title, do string) {
	l.out.Setup = "broken"
	refused := (*fs.PathError)(nil)
	isRefused := errors.As(err, &refused) // which says nothing about the backups
	if isRefused {
		title, do = "Rootcellar cannot read its own files", "Check that you are logged in as the person who made the setup, and that the files can be read."
	}
	idle := map[phase]string{jobStarting: "starting", jobSoon: "starting", jobStopped: "stopped", jobMissing: "missing"}
	switch {
	case b.running && b.holder.Hosted:
		l.out.Service = "running"
		do += " Rootcellar still runs, and goes on as before."
	case b.running:
		l.out.Service = "window"
		do += " Rootcellar still runs in a window, and goes on as before until that is closed."
	case isRefused: // and maybe also the file that tells whether it runs
		l.out.Service = "unknown"
	default:
		l.out.Service = cmp.Or(idle[b.idle()], "unknown")
		do += " No backups are made until this is solved."
		l.nothingRuns = true
	}
	l.wrong(Problem{Title: title, Do: do, Details: alert.Indent(err.Error())}, "broken "+title)
	l.serviceTitle = title
}

// running tells how Rootcellar runs.
func (l *look) running(s *session, b background) {
	o := &l.out
	now := b.phase(s.version)
	job := now
	if now == busy {
		job = b.idle()
	}
	// Another command that has the lock keeps the job waiting, which is no fault of it.
	starting := now == jobStarting || now == runsHosted && b.holder.Config == ""
	if !starting {
		l.App.starting = time.Time{}
	} else if l.App.starting.IsZero() || l.App.starting.After(l.now) {
		l.App.starting = l.now
	}
	switch job {
	case runsHosted:
		o.Service = "running"
		if b.holder.Config == "" {
			l.isStarting()
		}
	case runsWaiting: // the reason is among the issues
		o.Service = "running"
		l.nothingRuns, l.serviceTitle = true, "Rootcellar cannot start the backups"
	case runsOlder:
		fix := ""
		o.Service = "window"
		if b.holder.Hosted {
			o.Service, fix = "running", "restart"
		}
		l.service("older", "Your changes are not used yet", "Rootcellar runs with older settings. "+restartAdvice(b.holder), fix)
		if !b.holder.Hosted {
			l.inWindow(b)
		}
	case runsBeside, runsByHand:
		o.Service = "window"
		l.inWindow(b)
	case jobStarting:
		l.isStarting()
	case jobSoon:
		o.Service = "starting"
		l.busy = append(l.busy, "Rootcellar starts in a few minutes")
	case jobStopped:
		o.Service, l.nothingRuns = "stopped", true
		l.service("stopped", "Backups are stopped", "Rootcellar does not run, so nothing is backed up by itself. Press Start.", "start")
	case jobUnknown:
		o.Service, l.notKnown = "unknown", true
	default:
		o.Service, l.nothingRuns = "missing", true
		do := notInstalled + " " + l.installAdvice(l.c)
		if b.other != "" {
			do = fmt.Sprintf(otherSetup, b.other) + " To use this one instead, which ends the backups of the other one, run: " + l.command(l.c, "uninstall") + "\nAfter that: " + l.installAdvice(l.c)
		}
		l.service("missing", "Nothing is backed up by itself", do, "")
	}
	if b.unknown != nil {
		o.Notes = append(o.Notes, "Rootcellar cannot tell whether it runs in the background: "+b.unknown.Error())
	}
	if now == busy {
		o.Notes = append(o.Notes, fmt.Sprintf(`Rootcellar is busy with another command ("%s").`, b.holder.Command))
	}
}

// inWindow is for a copy that a person has started.
func (l *look) inWindow(b background) {
	do := leaveWindow
	if b.job == (service.Status{}) {
		do = "To let it run in the background: " + l.installAdvice(l.c)
	}
	l.service("window", "Backups end when a window is closed", `Somebody has started "rootcellar run" in a window, and backups are only made until that ends. `+do, "")
}

// isStarting is for a job that the system has started. It is not trusted for long.
func (l *look) isStarting() {
	l.out.Service = "starting"
	if l.now.Sub(l.App.starting) < startTimeout || l.App.starting.IsZero() {
		l.busy = append(l.busy, "Rootcellar is starting")
		return
	}
	l.nothingRuns = true
	l.service("does not start", "Rootcellar does not start", "No backups are made until this is solved. This file tells why: "+l.c.logOf(l.App.job.status), "")
}

// backups tells about the folders, and what status shows with them.
func (l *look) backups(s *session, setup *loadedSetup, b background) {
	o := &l.out
	issues := s.issues(b)
	anyRuns := false
	var working []string
	for _, f := range s.cfg.Folders {
		st := s.state.Folders[f.Path]
		folder := Folder{Path: f.Path, LastBackup: lastTime(st.LastSuccess, l.now), Unread: len(st.FailingFiles)}
		runs := b.backsUp(st)
		if runs {
			anyRuns = true
			folder.Progress = l.progress(f.Path, st)
			text := fmt.Sprintf(`Backing up "%s"`, baseName(f.Path))
			if p := folder.Progress.Percent; p >= 0 {
				text += fmt.Sprintf(", %d%%", p)
			}
			working = append(working, text)
		} else if b.running {
			folder.Next = nextTime(engine.NextBackup(f, st, l.now), l.now)
		}
		folder.Asked = b.running && l.c.dir.BackupRequested(f.Path)
		for _, i := range issues {
			if i.Folder == f.Path && !maybeSolved(i, runs) && folder.Problem == "" {
				folder.Problem = sentence(i.Title)
			}
		}
		if ago(st.LastSuccess, l.now) == "" || st.LastSuccess.IsZero() {
			l.first = cmp.Or(l.first, f.Path)
		} else if l.oldest.IsZero() || st.LastSuccess.Before(l.oldest) {
			l.oldest = st.LastSuccess
		}
		o.Folders = append(o.Folders, folder)
	}
	l.busy = append(working, l.busy...)

	for _, i := range issues {
		runs := anyRuns
		if i.Folder != "" {
			runs = slices.ContainsFunc(o.Folders, func(f Folder) bool { return f.Path == i.Folder && f.Progress != nil })
		}
		if maybeSolved(i, runs) {
			o.Notes = append(o.Notes, "Before the backup that runs now: "+i.Title+".")
			continue
		}
		cause := i.Cause
		if i.Waits {
			cause = ""
		}
		l.wrong(Problem{Title: sentence(i.Title), Do: i.Todo, Since: i.Since.Local().Format(timeFormat), Folder: i.Folder, Details: i.Message}, cause)
	}
	if e, failed := s.mailError(); failed && e.NoneWaiting {
		o.Notes = append(o.Notes, fmt.Sprintf("The last mail, on %s, could not be sent. No mail is waiting now, but the next one may fail too.", e.At.Local().Format(timeFormat)))
	} else if failed {
		l.wrong(Problem{Title: "A mail could not be sent, so you may not have been told about a problem",
			Do:    fmt.Sprintf("Check the settings for mail in %s. While Rootcellar runs, it keeps trying.", l.c.dir.Config()),
			Since: e.At.Local().Format(timeFormat), Details: alert.Indent(e.Text)}, "mail")
	}
	if note := s.noMailSetUp(); note != "" {
		o.Notes = append(o.Notes, note)
	}
	if s.state.CleanupPaused {
		o.Notes = append(o.Notes, "Cleanup is paused, so no old backups are deleted.")
	}
	l.leftOut(s, setup)
}

// leftOut tells what is not backed up.
func (l *look) leftOut(s *session, setup *loadedSetup) {
	add := func(format string, args ...any) { l.out.LeftOut = append(l.out.LeftOut, fmt.Sprintf(format, args...)) }
	if restic.KnowsCloudFiles && !s.cfg.CloudFiles {
		add("%s", strings.Join(strings.Fields(s.cloudNote()), " "))
	}
	if rules := setup.rules.Exclude; len(rules) > 0 {
		add("In all folders, what matches these rules: %s", strings.Join(rules, ", "))
	}
	for _, f := range setup.rules.Folders {
		if len(f.Exclude) > 0 {
			add("In %s, what matches these rules: %s", f.Path, strings.Join(f.Exclude, ", "))
		}
		if setup.ownFiles[f.Path] {
			add("In %s, the folder %s, which holds the keys of Rootcellar.", f.Path, l.c.dir)
		}
		if s.state.Folders[f.Path].NoSnapshot != "" {
			add("In %s, maybe some files: %s", f.Path, noShadowCopy)
		}
		if n := len(s.state.Folders[f.Path].FailingFiles); n > 0 {
			add("In %s, %s that could not be read.", f.Path, count(n, "file"))
		}
	}
}

func (l *look) progress(path string, st state.FolderState) *Progress {
	p := &Progress{Percent: -1, Note: resumes(st)}
	if ran := l.now.Sub(st.LastAttempt); ran >= 0 {
		p.Running = duration(ran)
	}
	if r, ok := progress.Read(l.c.dir.Progress(), path, st.LastAttempt, l.now); ok {
		p.Done, p.Speed, p.Left, p.Percent = progressParts(r)
	}
	return p
}

// nextTime tells when a backup is due.
func nextTime(t, now time.Time) string {
	const clock = "15:04"
	t, now = t.Local(), now.Local()
	day := func(t time.Time) string { return t.Format(time.DateOnly) }
	switch {
	case !t.After(now):
		return "soon"
	case day(t) == day(now):
		return "today at " + t.Format(clock)
	case day(t) == day(now.AddDate(0, 0, 1)):
		return "tomorrow at " + t.Format(clock)
	}
	return t.Format(timeFormat)
}

func sentence(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// loadedSetup is the configuration as it was read. To check it looks at the folders and at
// the target, which may be on a network that does not answer. So it is done once for each
// configuration, and nobody waits long for it.
type loadedSetup struct {
	text []byte
	home string

	checked chan struct{} // closed when the rest is known
	at      time.Time
	rules   *config.Config // without what leaveOut adds
	session *session
	// ownFiles has the folders that hold the data folder.
	ownFiles map[string]bool
	err      error

	waited bool
}

const (
	checkPatience = time.Second
	checkAgain    = 30 * time.Second // after an error, which may be solved without a change in the file
)

// load returns the configuration. The error is errNotSetUp if there is none.
func (a *App) load(c *call, now time.Time) (*loadedSetup, error) {
	text, err := os.ReadFile(c.dir.Config())
	if errors.Is(err, fs.ErrNotExist) {
		a.setup = nil
		return nil, errNotSetUp
	} else if err != nil {
		return nil, err
	}
	home, err := c.dir.Home()
	if err != nil {
		return nil, err
	}
	known := a.setup
	if known != nil && known.done() && known.err != nil && (now.Sub(known.at) >= checkAgain || now.Before(known.at)) {
		known = nil
	}
	if known == nil || known.home != home || !bytes.Equal(known.text, text) {
		known = &loadedSetup{text: text, home: home, at: now, checked: make(chan struct{})}
		a.setup = known
		own := *c
		own.ctx = context.WithoutCancel(c.ctx)
		go known.check(&own)
	}
	if !known.waited {
		known.waited = true
		select {
		case <-known.checked:
		case <-time.After(checkPatience):
		}
	}
	if known.done() {
		return known, known.err
	}
	return known.unchecked(c)
}

func (l *loadedSetup) done() bool {
	select {
	case <-l.checked:
		return true
	default:
		return false
	}
}

// check reads the configuration as the commands do.
func (l *loadedSetup) check(c *call) {
	defer close(l.checked)
	if l.rules, l.err = l.parse(c); l.err != nil {
		return
	}
	if l.session, l.err = c.loadConfig(); l.err != nil {
		return
	}
	l.ownFiles = map[string]bool{}
	for _, f := range l.rules.Folders {
		l.ownFiles[f.Path] = c.holdsOwnFiles(f.Path)
	}
}

func (l *loadedSetup) parse(c *call) (*config.Config, error) {
	cfg, err := config.Parse(l.text, l.home)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.dir.Config(), err)
	}
	return cfg, nil
}

// unchecked is the configuration without what the disks say, while that is not known.
func (l *loadedSetup) unchecked(c *call) (*loadedSetup, error) {
	cfg, err := l.parse(c)
	if err != nil {
		return nil, err
	}
	own := map[string]bool{}
	for _, f := range cfg.Folders {
		_, own[f.Path] = paths.Rel(f.Path, string(c.dir))
	}
	return &loadedSetup{rules: cfg, ownFiles: own, session: &session{call: c, cfg: cfg, home: l.home, version: cfg.Fingerprint()}}, nil
}
