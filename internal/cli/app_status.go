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
	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

// Overview is how the backups are, as status tells it. Its texts are for the person.
type Overview struct {
	Setup    string `json:"setup"`    // "none", "unfinished", "done", "broken"
	Level    string `json:"level"`    // "ok", "working", "attention", "stopped", "unknown"
	Headline string `json:"headline"` // one line
	// HeadlineCode says in a word or two what Headline does, so that the window can have it in
	// another language. Problem and Note have one too. docs/desktop.md lists them.
	HeadlineCode string    `json:"headlineCode"`
	Service      string    `json:"service"` // "running", "starting", "stopped", "missing", "window", "unknown"
	Folders      []Folder  `json:"folders"`
	Problems     []Problem `json:"problems"`
	LeftOut      []string  `json:"leftOut"` // what is not backed up
	Notes        []Note    `json:"notes"`   // what is good to know, but not wrong
	Command      string    `json:"command"` // what to type in a terminal in place of rootcellar

	// Causes has a name for each thing that is wrong and does not go away by itself. It is
	// the same for as long as that is wrong.
	Causes []Cause `json:"-"`
}

// Cause is one thing that is wrong.
type Cause struct {
	Name  string
	Title string // of its problem
}

// Note is something that is good to know.
type Note struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// Folder is one folder that is backed up.
type Folder struct {
	Path       string    `json:"path"`       // or "photos" for the Photos library, which has no folder to show
	LastBackup string    `json:"lastBackup"` // when it was done, or "never"
	Began      string    `json:"began"`      // when that began, and how long it took; "" if not known
	Next       string    `json:"next"`       // when; "" if that is not known, a backup of it runs, or it waits for another one
	WaitsFor   string    `json:"waitsFor"`   // the folder whose backup must end before the one of this, as Path, or ""
	NoPower    bool      `json:"noPower"`    // it is due, and waits until the computer is plugged in
	NoAccess   bool      `json:"noAccess"`   // its first backup waits for Full Disk Access
	CutOff     bool      `json:"cutOff"`     // its last backup was stopped before it had ended, and goes on when it is its turn
	Asked      bool      `json:"asked"`      // a person has asked for a backup, which has not been seen yet
	Progress   *Progress `json:"progress"`   // of the backup that runs, or nil
	Problem    string    `json:"problem"`    // the title of the first one, or ""
	Unread     int       `json:"unread"`     // how many files could not be read
	Photos     []string  `json:"photos"`     // how far the Photos library or what is only in the cloud is, in lines
}

// Progress is how far a backup is. What is not known is "".
type Progress struct {
	Percent int    `json:"percent"` // -1 if not known
	Done    string `json:"done"`
	Left    string `json:"left"` // time
	Speed   string `json:"speed"`
	Network string `json:"network"` // what goes to the server, or ""
	Running string `json:"running"` // for how long, or "" in the first minute
	Note    string `json:"note"`
}

// Problem is something that is wrong now.
type Problem struct {
	Code    string `json:"code"`
	Title   string `json:"title"`
	Do      string `json:"do"`      // what the person can do
	Since   string `json:"since"`   // or ""
	Folder  string `json:"folder"`  // as Folder.Path, if it is about one
	Details string `json:"details"` // the technical message, or the files
	Service bool   `json:"service"` // it is about how Rootcellar runs, and not about the backups
	Fix     string `json:"fix"`     // what solves it: "start", "restart", "install", "update", "access" or ""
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
	for i := range l.out.Problems {
		p := &l.out.Problems[i]
		p.Do, p.Details = a.inWindow(c, p.Do), a.inWindow(c, p.Details)
	}
	for i := range l.out.Notes {
		l.out.Notes[i].Text = a.inWindow(c, l.out.Notes[i].Text)
	}
	return l.out, nil
}

// look is one Overview while it is made.
type look struct {
	*App
	c   *call
	now time.Time
	out Overview

	// What decide needs to know.
	nothingRuns  bool      // no backups are made by itself
	notKnown     bool      // something that matters could not be found out
	busy         []Note    // what goes on, most important first
	oldest       time.Time // when the last backup was done, of the folder where that is longest ago
	first        string    // a folder that has no backup yet
	server       bool      // the target is a server, so the traffic to it is known
	noSpace      bool      // the photos wait for space, so not all are in the backup
	serviceTitle Note      // what is wrong with how Rootcellar runs
}

// decide sets Level and Headline. Several things can be true at once, and this is their
// order. What is wrong comes before what goes on, and "ok" is only what is left when
// everything was looked at:
//
//  1. stopped: no backups are made by itself, whatever else is true.
//  2. attention: something is wrong that a person should look at. Backups may go on.
//  3. unknown: nothing wrong is seen, but not everything could be looked at.
//  4. working: a backup runs, Rootcellar is starting, the photos wait for space, or a folder
//     waits for its first.
//  5. ok: the background job runs, and every folder has a backup that is new enough.
func (l *look) decide() {
	o := &l.out
	set := func(level, code, headline string) { o.Level, o.HeadlineCode, o.Headline = level, code, headline }
	switch {
	case l.nothingRuns:
		set("stopped", l.serviceTitle.Code, l.serviceTitle.Text)
	case len(o.Problems) == 1:
		set("attention", o.Problems[0].Code, shortTitle(o.Problems[0]))
	case len(o.Problems) > 1:
		set("attention", "problems", fmt.Sprintf("%d problems need attention", len(o.Problems)))
	case l.notKnown:
		set("unknown", "unknown", "Rootcellar cannot tell how your backups are")
	case len(l.busy) > 0:
		set("working", l.busy[0].Code, l.busy[0].Text)
	case l.noSpace:
		set("working", "photos-wait", "The Photos library waits for space on this Mac")
	case l.first != "":
		set("working", "first-backup", fmt.Sprintf(`%s waits for its first backup`, l.nameOf(l.first)))
	case o.Setup == "done" && o.Service == "running" && !l.oldest.IsZero():
		// It may have ended since l.now.
		age := cmp.Or(ago(l.oldest, l.now), ago(l.now, l.now))
		if len(o.Folders) == 1 {
			set("ok", "last-backup", "Last backup "+age)
		} else {
			set("ok", "all-backed-up", "All folders are backed up, the oldest backup "+age)
		}
	default: // which should not be possible
		set("unknown", "unknown", "Rootcellar cannot tell how your backups are")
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

// nameOf is what a folder is called at the start of a headline.
func (l *look) nameOf(path string) string {
	if l.c.isPhotos(path) {
		return photosName
	}
	return `"` + baseName(path) + `"`
}

// wrong adds a problem. cause is as in alert.Issue, or "" if it may go away by itself.
func (l *look) wrong(p Problem, cause string) {
	l.out.Problems = append(l.out.Problems, p)
	if cause != "" {
		l.out.Causes = append(l.out.Causes, Cause{cause, shortTitle(p)})
	}
}

// service adds what is wrong with how Rootcellar runs.
func (l *look) service(code, title, do, fix string) {
	l.serviceTitle = Note{code, title}
	l.wrong(Problem{Code: code, Title: title, Do: do, Service: true, Fix: fix}, code)
}

func (l *look) note(code, text string) { l.out.Notes = append(l.out.Notes, Note{code, text}) }

func (l *look) look() {
	// Lists, and not null, for the page.
	l.out = Overview{Setup: "done", Service: "unknown", Folders: []Folder{}, Problems: []Problem{}, LeftOut: []string{}, Notes: []Note{}, Command: l.commandName()}
	setup, err := l.load(l.c, l.now)
	if errors.Is(err, errNotSetUp) {
		l.notSetUp("none", "Rootcellar is not set up yet")
		return
	}
	b := l.background(l.c)
	if err != nil {
		l.cannotRead(b, err, "settings", "The settings cannot be used", "The message tells what to correct.")
		return
	}
	s := *setup.session
	s.call = l.c
	s.state, err = state.Load(l.c.dir.State())
	switch {
	case errors.Is(err, state.ErrNewer):
		l.cannotRead(b, err, "newer-version", "Another version of Rootcellar was used here", "Install the newest version. Your backups are not affected.")
		return
	case err != nil:
		l.cannotRead(b, err, "state", "Rootcellar cannot read what it knows about your backups",
			"Your backups are not affected. This command sets it right, and asks for your recovery code: "+l.command(l.c, "setup --join"))
		return
	case !s.state.RecoveryConfirmed:
		l.notSetUp("unfinished", "The setup is not finished")
		return
	}
	l.running(&s, b)
	l.backups(&s, setup, b)
	l.version(b)
}

func (l *look) notSetUp(setup, headline string) {
	l.out.Setup, l.out.Service = setup, "missing"
	l.nothingRuns, l.serviceTitle = true, Note{setup, headline}
	l.out.Causes = []Cause{{"setup " + setup, headline}}
}

// cannotRead is for when the files do not tell how the backups are.
func (l *look) cannotRead(b background, err error, code, title, do string) {
	l.out.Setup = "broken"
	refused := (*fs.PathError)(nil)
	isRefused := errors.As(err, &refused) // which says nothing about the backups
	if isRefused {
		code, title, do = "refused", "Rootcellar cannot read its own files", "Check that you are logged in as the person who made the setup, and that the files can be read."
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
	l.wrong(Problem{Code: code, Title: title, Do: do, Details: alert.Indent(err.Error())}, "broken "+code)
	l.serviceTitle = Note{code, title}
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
	if now == jobStarting || now == runsHosted && b.holder.Config == "" {
		l.App.starting.look(l.now)
	} else {
		l.App.starting = awake{}
	}
	switch job {
	case runsHosted:
		o.Service = "running"
		if b.holder.Config == "" {
			l.isStarting()
		}
	case runsWaiting: // the reason is among the issues
		o.Service = "running"
		l.nothingRuns, l.serviceTitle = true, Note{restic.CannotStart.String(), "Rootcellar cannot start the backups"}
	case runsOlder:
		fix := ""
		o.Service = "window"
		if b.orphan() { // installing it again solves both
			o.Service = "running"
			break
		}
		if b.holder.Hosted {
			o.Service, fix = "running", "restart"
		}
		l.service("older", "Your changes are not used yet", "Rootcellar runs with older settings. "+restartAdvice(b.holder), fix)
		if !b.holder.Hosted {
			l.byHand(b)
		}
	case runsBeside, runsByHand:
		o.Service = "window"
		l.byHand(b)
	case jobStarting:
		l.isStarting()
	case jobSoon:
		o.Service = "starting"
		l.busy = append(l.busy, Note{"soon", "Rootcellar starts in a few minutes"})
	case jobStopped:
		o.Service, l.nothingRuns = "stopped", true
		l.service("stopped", "Backups are stopped", "Rootcellar is stopped, so nothing is backed up by itself. Press Start.", "start")
	case jobUnknown:
		o.Service, l.notKnown = "unknown", true
	default:
		o.Service, l.nothingRuns = "missing", true
		do, fix := l.installThis(b, l.installs(l.c))
		l.service("missing", "Nothing is backed up by itself", do, fix)
	}
	if b.orphan() {
		do, _ := l.installThis(b, false) // as Install does not stop a copy that the system does not know
		l.wrong(Problem{Code: "not-installed", Title: "Backups end when this computer restarts",
			Do: "Rootcellar still runs, but nothing starts it the next time. " + do, Service: true}, "not-installed")
	}
	if b.unknown != nil {
		l.note("job-unknown", "Rootcellar cannot tell whether it runs in the background: "+b.unknown.Error())
	}
	if now == busy {
		l.note("busy", fmt.Sprintf(`Rootcellar is busy with another command ("%s").`, b.holder.Command))
	}
}

// installThis says how this setup gets the job, which it does not have. With here, this
// window does it, and fix is its button.
func (l *look) installThis(b background, here bool) (do, fix string) {
	if b.other == "" && here {
		return "Rootcellar is set up, but not installed to run in the background. Press Start backups.", "install"
	} else if b.other == "" {
		return notInstalled + " " + l.installAdvice(l.c), ""
	}
	return fmt.Sprintf(otherSetup, b.other) + " To use this one instead, which ends the backups of the other one, run: " +
		l.command(l.c, "uninstall") + "\nAfter that: " + l.installAdvice(l.c), ""
}

// installs tells whether Install can work in this program. That does not change while it runs.
func (a *App) installs(c *call) bool {
	a.installChecks.Do(func() {
		if onWindows { // where Check is for the administrator
			a.canInstall = a.tool != ""
		} else {
			a.canInstall = c.Service.Check() == nil
		}
	})
	return a.canInstall
}

// byHand is for a copy that a person has started.
func (l *look) byHand(b background) {
	do := leaveWindow
	if b.job == (service.Status{}) {
		do = "To let it run in the background: " + l.installAdvice(l.c)
	}
	l.service("window", "Backups end when a window is closed", "Somebody has started Rootcellar in a window, and backups are only made until that ends. "+do, "")
}

// isStarting is for a job that the system has started. It is not trusted for long.
func (l *look) isStarting() {
	l.out.Service = "starting"
	if l.App.starting.time < startTimeout {
		l.busy = append(l.busy, Note{"starting", "Rootcellar is starting"})
		return
	}
	l.nothingRuns = true
	l.service("does-not-start", "Rootcellar does not start", "No backups are made until this is solved. This file tells why: "+l.c.logOf(l.App.job.status), "")
}

// awake is for how long something has been so, without the time that the computer slept. No
// clock leaves that out on all systems, so it counts from look to look.
type awake struct {
	time time.Duration
	last time.Time
}

// lookedWithin is more than the time between two looks: the tray icon has the longest.
const lookedWithin = 45 * time.Second

func (a *awake) look(now time.Time) {
	if d := now.Sub(a.last); d > 0 && d <= lookedWithin {
		a.time += d
	}
	a.last = now
}

// clockLeeway is how far into the future a backup may be. It can end while Overview looks.
const clockLeeway = time.Minute

// backups tells about the folders, and what status shows with them.
func (l *look) backups(s *session, setup *loadedSetup, b background) {
	o := &l.out
	issues := s.issues(b)
	runsNow, waiting := s.turns(b, l.now)
	future := ""
	l.server = s.cfg.Target.IsServer()
	for _, f := range s.cfg.Folders {
		st := s.state.Folders[f.Path]
		done, began := lastBackup(st, l.now)
		folder := Folder{Path: l.c.forApp(f.Path), LastBackup: done, Began: began, Unread: unread(st), Photos: []string{}}
		runs := f.Path == runsNow
		working := true // as in status
		if l.c.isPhotos(f.Path) {
			folder.Photos, working = l.c.photosFacts(runs)
			l.noSpace = !runs && l.c.photosWaitForSpace()
		}
		if facts, uploading, ok := s.cloudFacts(f.Path, runs); ok {
			folder.Photos, working = facts, uploading
		}
		if runs {
			folder.Progress = l.progress(f.Path, st, working)
			text := "Backing up " + lower(l.nameOf(f.Path))
			if p := folder.Progress.Percent; p >= 0 {
				text += fmt.Sprintf(", %d%%", p)
			}
			l.busy = append([]Note{{"backing-up", text}}, l.busy...)
		} else if s.waitsForAccess(b) {
			folder.NoAccess = true
		} else if s.waitsForPower(b, f, runsNow, l.now) {
			folder.NoPower, folder.CutOff = true, st.NoPower
		} else if slices.Contains(waiting, f.Path) {
			folder.WaitsFor, folder.CutOff = l.c.forApp(runsNow), unfinished(st)
		} else if b.running {
			folder.Next = nextTime(engine.NextBackup(f, st, l.now), l.now)
		}
		folder.Asked = b.running && l.c.dir.BackupRequested(f.Path)
		for _, i := range issues {
			if i.Folder == f.Path && !maybeSolved(i, runs) && folder.Problem == "" {
				folder.Problem = sentence(i.Title)
			}
		}
		if st.LastSuccess.IsZero() {
			l.first = cmp.Or(l.first, f.Path)
		} else if st.LastSuccess.After(l.now.Add(clockLeeway)) {
			future = cmp.Or(future, f.Path)
		} else if at := lastDone(st); l.oldest.IsZero() || at.Before(l.oldest) {
			l.oldest = at
		}
		o.Folders = append(o.Folders, folder)
	}
	if future != "" { // which the next backup of it solves
		l.wrong(Problem{Code: "clock", Title: "The clock of this computer seems to have been changed",
			Do: fmt.Sprintf(`The last backup of %s has a time that has not come yet, so Rootcellar cannot tell how old it is. Check the date and the time of this computer. If they are right, press Back up now.`, lower(l.nameOf(future)))}, "")
	}

	for _, i := range issues {
		if maybeSolved(i, runsNow != "" && (i.Folder == "" || i.Folder == runsNow)) {
			l.note("before-"+i.Code, "Before the backup that runs now: "+i.Title+".")
			continue
		}
		cause := i.Cause
		if i.Waits {
			cause = ""
		}
		do, fix := l.todo(i, b)
		l.wrong(Problem{Code: i.Code, Title: sentence(i.Title), Do: do, Fix: fix, Since: i.Since.Local().Format(timeFormat), Folder: l.c.forApp(i.Folder), Details: l.c.withoutPhotosFolder(i.Message)}, cause)
	}
	if s.lacksMailPassword(b) { // and so no mail that waits can be sent either
		l.wrong(Problem{Code: "mail-password", Title: "No mail can be sent, so nobody is told when a backup fails",
			Do: "Rootcellar runs without the password for the mail server. Type it again under Mail on the page " + changePage + "."}, "mail-password")
	} else if e, failed := s.mailError(); failed && e.NoneWaiting {
		l.note("last-mail", fmt.Sprintf("The last mail, on %s, could not be sent. No mail is waiting now, but the next one may fail too.", e.At.Local().Format(timeFormat)))
	} else if failed {
		l.wrong(Problem{Code: "mail", Title: "A mail could not be sent, so you may not have been told about a problem",
			Do:    "Check the settings under Mail on the page " + changePage + ", and send a test mail there. While Rootcellar runs, it keeps trying.",
			Since: e.At.Local().Format(timeFormat), Details: alert.Indent(e.Text)}, "mail")
	}
	if note := s.startedOffline(b, issues); note != "" && runsNow == "" {
		l.note("started-offline", note)
	}
	if s.cfg.Alert.MailTo == "" {
		l.note("no-mail", "You get no mail when a backup fails. You can turn that on under Mail on the page "+changePage+".")
	}
	if s.state.CleanupPaused {
		l.note("cleanup-paused", "Cleanup is paused, so no old backups are deleted.")
	}
	if note := s.keepsBackups(); note != "" {
		l.note("storage-keeps", note)
	}
	l.leftOut(s, setup)
}

// leftOut tells what is not backed up.
func (l *look) leftOut(s *session, setup *loadedSetup) {
	add := func(format string, args ...any) { l.out.LeftOut = append(l.out.LeftOut, fmt.Sprintf(format, args...)) }
	if note := l.inWindow(l.c, strings.Join(strings.Fields(s.cloudNote()), " ")); s.cfg.CloudFiles && note != "" {
		l.note("cloud-files", note)
	} else if note != "" {
		add("%s", note)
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
		if n := unread(s.state.Folders[f.Path]); n > 0 {
			add("In %s, %s that could not be read.", f.Path, count(n, "file"))
		}
	}
	if n := unread(s.state.Folders[l.c.photosFolder()]); n > 0 && s.cfg.Photos != nil {
		add("Of the Photos library, %d that could not be fetched from Photos.", n)
	}
	if setup.photosNote != "" {
		add("%s", l.inWindow(l.c, unwrapped(setup.photosNote)))
	}
}

// unread is how many files the newest backup could not read. The state does not list them all.
func unread(st state.FolderState) int { return max(len(st.FailingFiles), st.Unreadable) }

// progress is without numbers if restic does not work now, as they are then old.
func (l *look) progress(path string, st state.FolderState, working bool) *Progress {
	p := &Progress{Percent: -1, Note: resumes(st)}
	if ran := l.now.Sub(st.LastAttempt); ran >= time.Minute {
		p.Running = duration(ran)
	}
	if r, ok := progress.Read(l.c.dir.Progress(), path, st.LastAttempt, l.now); ok && working {
		p.Done, p.Speed, p.Left, p.Percent = progressParts(r)
	}
	if t, ok := progress.ReadTraffic(l.c.dir.Traffic(), st.LastAttempt, l.now); ok && working && l.server {
		p.Network = count(t.Connections, "connection")
		if t.SpeedKnown {
			p.Network = size(t.Speed) + "/s over " + p.Network
		}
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
// the target, which may be on a network that does not answer. So it is only done now and
// then, and nobody waits long for it.
type loadedSetup struct {
	text []byte
	home string

	checked chan struct{} // closed when the rest is known
	at      time.Time
	rules   *config.Config // without what leaveOut adds
	session *session
	// ownFiles has the folders that hold the data folder.
	ownFiles   map[string]bool
	photosNote string // as in session
	err        error

	waited bool
}

const (
	checkPatience = time.Second
	checkAgain    = 30 * time.Second // after an error, which may be solved without a change in the file
	// checkGoodAgain is for what was right, as a link or a disk may lead to somewhere else now.
	checkGoodAgain = 5 * time.Minute
)

// load returns the configuration. The error is errNotSetUp if there is none.
func (a *App) load(c *call, now time.Time) (*loadedSetup, error) {
	text, err := atomicfile.Read(c.dir.Config())
	if errors.Is(err, fs.ErrNotExist) {
		a.setup, a.checking = nil, nil
		return nil, errNotSetUp
	} else if err != nil {
		return nil, err
	}
	home, err := a.homeOf(c.dir)
	if err != nil {
		return nil, err
	}
	if a.setup == nil || a.setup.home != home || !bytes.Equal(a.setup.text, text) {
		a.setup, a.checking = startCheck(c, text, home, now), nil
	}
	known := a.setup
	if a.checking == nil && known.outdated(now) {
		a.checking = startCheck(c, text, home, now)
	}
	if a.checking != nil && a.checking.done() { // until then, the last result counts
		known = a.checking
		a.setup, a.checking = known, nil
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

// homeOf is dir.Home. Where no file tells it, Windows needs long to find it out, and so what
// it said is kept.
func (a *App) homeOf(dir datadir.Dir) (string, error) {
	if _, err := os.Lstat(dir.HomeFile()); !errors.Is(err, fs.ErrNotExist) {
		a.home = ""
		return dir.Home()
	}
	if a.home != "" {
		return a.home, nil
	}
	home, err := dir.Home()
	if err == nil {
		a.home = home
	}
	return home, err
}

func startCheck(c *call, text []byte, home string, now time.Time) *loadedSetup {
	l := &loadedSetup{text: text, home: home, at: now, checked: make(chan struct{})}
	own := *c
	own.ctx = context.WithoutCancel(c.ctx)
	go l.check(&own)
	return l
}

// outdated tells whether it is time to check the same again.
func (l *loadedSetup) outdated(now time.Time) bool {
	if !l.done() {
		return false
	}
	limit := checkGoodAgain
	if l.err != nil {
		limit = checkAgain
	}
	return now.Sub(l.at) >= limit || now.Before(l.at)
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
	l.photosNote = l.session.photosNote()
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
	all := *cfg
	all.Folders = slices.Clone(cfg.Folders)
	if err := c.addPhotos(&all); err != nil {
		return nil, err
	}
	return &loadedSetup{rules: cfg, ownFiles: own, session: &session{call: c, cfg: &all, home: l.home, version: cfg.Fingerprint()}}, nil
}
