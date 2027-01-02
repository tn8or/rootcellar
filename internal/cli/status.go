// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

const noShadowCopy = "Windows could not make a shadow copy, so files that were in use may be missing."

const timeFormat = "2 January 2006 at 15:04"

// cloudNote tells what happens to files that are only in the cloud, or is "" where
// restic does not know them.
func (s *session) cloudNote() string {
	switch {
	case !restic.KnowsCloudFiles:
		return ""
	case s.cfg.CloudFiles:
		return `cloud_files is true, so files that are only in the cloud, as OneDrive, iCloud and Dropbox
can keep them, are to be fetched and backed up too.
` + s.cloudWarning() + `
To leave them out, set cloud_files to false in the configuration.`
	}
	return `Files that are only in the cloud, as OneDrive, iCloud and Dropbox can keep them, are
not in the backups. To include them all, set cloud_files to true in the configuration.
` + s.cloudWarning()
}

func (c *call) status() error {
	if _, err := c.loadConfig(); err != nil && !errors.Is(err, errNotSetUp) {
		// Nothing else tells this about the background job, as it knows nobody to mail.
		if holder, held := c.dir.Holder(); held && holder.Command == "run" && holder.Config != "" {
			return notedError{err, "Rootcellar is running, and goes on with the configuration as it was before. When you have\ncorrected this, " + lower(restart(holder)) + "."}
		}
		return notedError{err, "No backups are made until this is solved, and there is no mail about it."}
	}
	// Before the state, so that a backup in that is never from after the lock.
	holder, held := c.dir.Holder()
	b := backgroundOf(holder, held, c.job)
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	now := time.Now()
	const stopped = `Rootcellar is installed, but stopped, so nothing is backed up by itself. Start it with "rootcellar start".`
	const soon = `Rootcellar has not started yet. It starts by itself a few minutes after the computer does. To start it now, run "rootcellar start".`
	const starting = "Rootcellar has started in the background, but does not back up yet. If this does not change within a minute, the log tells why:\n\n  %s"
	sayIdle := func() {
		switch b.idle() {
		case jobStarting:
			c.say(starting, c.jobLog())
		case jobSoon:
			c.say(soon)
		case jobStopped:
			c.say(stopped)
		}
	}
	switch b.phase(s.version) {
	case runsOlder:
		c.say("Rootcellar is running, but with an older configuration than the one in\n%s. %s, or the changes are not used.", c.dir.Config(), restart(holder))
	case runsBeside:
		c.say("Rootcellar is running in a window. The background job cannot start until you stop it there.")
	case runsWaiting:
		c.say("Rootcellar runs in the background, but cannot start the backups. What is wrong is told below.")
	case runsHosted:
		if b.unknown == nil {
			c.say("Rootcellar runs in the background.")
		} else {
			c.say("Rootcellar is running.")
		}
	case runsByHand:
		c.say("Rootcellar runs in a window, and not in the background, so it stops when that is closed.")
	case jobMissing:
		c.say(`Rootcellar is not running, so nothing is backed up by itself. Start it with "rootcellar run".`)
	case busy:
		c.say(`Rootcellar is busy with another command ("%s").`, holder.Command)
		sayIdle()
	default: // jobUnknown is told below
		sayIdle()
	}

	c.say("%s", versionText(c.Version, holder, b.running))
	if b.unknown != nil {
		c.say("Rootcellar cannot tell whether it runs in the background: %v", b.unknown)
	} else if b.other != "" {
		c.say("The background job on this computer backs up another setup, with the data folder %s", b.other)
	}

	issues := s.issues(b)
	anyRuns := false
	runsNow, waiting := s.turns(b, now)
	network := "" // of the backup that runs
	for _, f := range s.cfg.Folders {
		st := s.state.Folders[f.Path]
		c.say("\n%s\n%s", c.folderName(f.Path), lastBackupText(st, now))
		c.sayOwnFiles(f.Path)
		runs := f.Path == runsNow
		working := true // restic, and not only what comes before it
		if c.isPhotos(f.Path) {
			working = c.sayPhotos(runs, now)
		}
		if facts, uploading, ok := s.cloudFacts(f.Path, runs); ok {
			working = uploading
			for _, fact := range facts {
				c.say("  %s", fact)
			}
		}
		if s.waitsForAccess(b) {
			c.say("  Waiting for Full Disk Access. To back up without it, run: %s", c.command("backup"))
		} else if s.waitsForPower(b, f, runsNow, now) {
			c.say("  Waiting until this computer is plugged in, as on_battery is false in the configuration.\n  To back up now, run: %s", c.command("backup"))
		} else if slices.Contains(waiting, f.Path) {
			c.say("  Waiting for its turn. Running now: %s", c.folderName(runsNow))
			if unfinished(st) {
				c.say("  It was stopped before it had ended, and then goes on with what is left")
			}
		}
		if runs {
			anyRuns = true
			c.say("%s", runningText(st.LastAttempt, now))
			if r, ok := progress.Read(c.dir.Progress(), f.Path, st.LastAttempt, now); ok && working {
				c.say("%s", progressText(r))
			}
			if t, ok := progress.ReadTraffic(c.dir.Traffic(), st.LastAttempt, now); ok && working && s.cfg.Target.IsServer() {
				network = trafficText(t)
			}
			if note := resumes(st); note != "" {
				c.say("  %s", note)
			}
		}
		c.sayIssues(issues, f.Path, runs)
		if st.NoSnapshot != "" {
			c.say("  %s\n  Details:\n%s", noShadowCopy, alert.Indent(st.NoSnapshot))
		}
	}

	if network != "" {
		c.say("\nNetwork\n%s", network)
	}
	if note := s.photosNote(); note != "" {
		c.say("\n%s", note)
	}
	if note := s.cloudNote(); note != "" {
		c.say("\n%s", note)
	}

	c.say("\nThe backup storage: %s\n  Last check for damage: %s\n  Last removal of old backups: %s",
		address(s.cfg.Target), lastTime(s.state.Check.LastSuccess, now), lastTime(s.state.Forget.LastSuccess, now))
	if note := s.keepsBackups(); note != "" {
		c.say("  %s", note)
	}
	if s.state.CleanupPaused {
		c.say(`  Cleanup is paused, so nothing is deleted, until you run "rootcellar resume-cleanup".`)
		if at := s.state.CheckedAll; !at.IsZero() {
			c.say("  A check has read all data and found no damage: %s", lastTime(at, now))
		}
	}
	c.sayIssues(issues, "", anyRuns)
	if note := s.startedOffline(b, issues); note != "" {
		c.say("  %s", note)
	}
	if e, failed := s.mailError(); failed {
		what, trying := "PROBLEM: a mail could not be sent on %s, so you may not have been told\nabout a problem.", " While Rootcellar runs, it keeps trying."
		if e.NoneWaiting {
			what, trying = "The last mail, on %s, could not be sent. No mail is waiting now,\nbut the next one may fail too.", ""
		}
		c.say("\n"+what+"\n  What to do: Check the settings for mail in %s, and run\n  \"rootcellar test-mail\".%s\n  Details:\n  %s",
			e.At.Local().Format(timeFormat), c.dir.Config(), trying, e.Text)
	}
	if warning := s.noMail(); warning != "" {
		c.say("\n%s", warning)
	} else if s.lacksMailPassword(b) {
		c.say("\nRootcellar runs without the password for the mail server, so no mail can be sent and nobody\nwill be told when a backup fails. To store it again, run: %s", c.command("setup --mail-password"))
	}
	return nil
}

// versionText tells which version this program is, and which one runs if that is another.
func versionText(own string, holder datadir.HeldError, running bool) string {
	if !running || holder.Version == own {
		return "Version: " + own
	}
	where, other := "in the window", holder.Version
	if holder.Hosted {
		where = "in the background"
	}
	if other == "" && holder.Config == "" { // it tells both at the same time
		return fmt.Sprintf("Version of this command: %s\nRootcellar is starting %s, and has not told its version yet.", own, where)
	}
	if other == "" {
		other = "not known, as it is from before this was told"
	}
	return fmt.Sprintf("Version that runs %s: %s\nVersion of this command, which is another: %s", where, other, own)
}

// lastBackupText tells when the last backup of a folder was done, and when it began, as
// what was changed after that may not be in it.
func lastBackupText(st state.FolderState, now time.Time) string {
	done, began := lastBackup(st, now)
	if began == "" {
		return "  Last backup: " + done
	}
	return "  Last backup: done " + done + "\n  " + began
}

// lastDone returns when the last backup of a folder was done, or when it began if that is
// not known, as after the clock was set back.
func lastDone(st state.FolderState) time.Time {
	if st.LastSuccess.IsZero() || st.NoSuccessSince.Before(st.LastSuccess) {
		return st.LastSuccess
	}
	return st.NoSuccessSince
}

// lastBackup returns when the last backup of a folder was done, or "never", and when it
// began and how long it took. Without that, done is when it began.
func lastBackup(st state.FolderState, now time.Time) (done, began string) {
	start, end := st.LastSuccess, lastDone(st)
	if start.IsZero() || st.NoSuccessSince.Before(start) {
		return lastTime(start, now), ""
	}
	took := "less than a minute"
	if d := end.Sub(start); d >= time.Minute {
		took = duration(d)
	}
	return lastTime(end, now), fmt.Sprintf("It began %s, and took %s", start.Local().Format(timeFormat), took)
}

func lower(s string) string { return strings.ToLower(s[:1]) + s[1:] }

// resumes tells that a backup that runs goes on with an earlier one, or is "".
func resumes(f state.FolderState) string {
	switch {
	case f.Failures.Count+f.Failures.Offline == 0:
		return ""
	case f.LastSuccess.IsZero():
		return "No backup has been completed yet, this session will try to resume previous transfers if possible"
	}
	return "This session will try to resume previous transfers if possible"
}

// phase is how Rootcellar runs, if it does.
type phase int

const (
	jobUnknown  phase = iota // nothing runs, and the system does not tell about the job
	jobMissing               // nothing runs, and no job is installed for this setup
	jobStopped               // it is installed
	jobSoon                  // the system starts it soon
	jobStarting              // it has started, but does not have the lock yet
	busy                     // another command has the lock; see background.idle for the job
	runsOlder                // with an older configuration
	runsBeside               // by hand, and the job cannot start because of it
	runsByHand               // in a window, so it ends with that
	runsWaiting              // the job, which cannot start the backups
	runsHosted               // the job, as it should
)

// background is what makes the backups when nobody asks.
type background struct {
	holder  datadir.HeldError
	held    bool
	running bool           // by the job or by hand
	job     service.Status // empty if it is not known, or is for another setup
	other   string         // the data folder of that
	unknown error          // why the job is not known
}

func backgroundOf(holder datadir.HeldError, held bool, query func() (service.Status, string, error)) background {
	b := background{holder: holder, held: held, running: held && holder.Command == "run"}
	b.job, b.other, b.unknown = query()
	if b.unknown != nil || b.other != "" {
		b.job = service.Status{} // the rest can still be told
	}
	return b
}

// phase is for a setup whose configuration has the fingerprint version.
func (b background) phase(version string) phase {
	switch {
	case b.running && b.holder.Config != "" && b.holder.Config != version:
		return runsOlder
	case b.running && !b.holder.Hosted && b.job.Running:
		return runsBeside
	case b.running && waitsToStart(b.holder):
		return runsWaiting
	case b.running && b.holder.Hosted:
		return runsHosted
	case b.running:
		return runsByHand
	case b.held:
		return busy
	}
	return b.idle()
}

// idle is how the job is while it does not have the lock.
func (b background) idle() phase {
	switch {
	case b.job.Running:
		return jobStarting
	case b.job.Soon:
		return jobSoon
	case b.job.Installed:
		return jobStopped
	case b.unknown != nil:
		return jobUnknown
	}
	return jobMissing
}

// orphan tells whether the system has started the copy that runs, but has no job for it any
// more, so that it is not started again.
func (b background) orphan() bool {
	return b.running && b.holder.Hosted && b.unknown == nil && !b.job.Installed
}

// turns returns the folder whose backup runs, or "", and those that wait for it to end. Only
// one runs at a time, so the others that have not ended were stopped. So was one that began
// before the copy that has the lock, as when the power went.
func (s *session) turns(b background, now time.Time) (runs string, waiting []string) {
	if !b.running && !(b.held && b.holder.Command == "backup") {
		return "", nil
	}
	var began time.Time
	for _, f := range s.cfg.Folders {
		if st := s.state.Folders[f.Path]; unfinished(st) && !st.NoPower && st.LastAttempt.After(began) && !st.LastAttempt.Before(b.holder.Since) {
			runs, began = f.Path, st.LastAttempt
		}
	}
	if runs == "" || !b.running { // as the command backup only does what it was told
		return runs, nil
	}
	for _, f := range (&engine.Engine{Cfg: s.cfg, State: s.state}).Due(now) {
		if f.Path != runs {
			waiting = append(waiting, f.Path)
		}
	}
	return runs, waiting
}

// waitsForPower tells whether the backup of a folder is due, but waits until the computer is
// plugged in. runsNow is the folder whose backup runs.
func (s *session) waitsForPower(b background, f config.Folder, runsNow string, now time.Time) bool {
	st := s.state.Folders[f.Path]
	return b.running && s.state.Unplugged && !s.cfg.OnBattery && f.Path != runsNow && !st.ByPerson &&
		(st.Asked || !engine.NextBackup(f, st, now).After(now))
}

// waitsForAccess tells whether the first backup waits until Rootcellar has Full Disk
// Access, or a person says to go on without. What was just asked for counts.
func (s *session) waitsForAccess(b background) bool {
	return b.running && s.state.NoFullAccess && s.awaitsAccess()
}

// awaitsAccess is engine.AwaitsAccess, where a person may just have said not to wait,
// or asked for a backup, which says the same.
func (s *session) awaitsAccess() bool {
	return engine.AwaitsAccess(s.state) && !s.dir.WithoutAccessRequested() && !slices.ContainsFunc(folderPaths(s.cfg.Folders), s.dir.BackupRequested)
}

// issues returns what is wrong now.
func (s *session) issues(b background) []alert.Issue {
	alerter := s.alerter()
	alerter.AllFiles = s.files
	alerter.MacJob = onMac && b.job.Installed
	alerter.ReadsOpenFiles = alerter.ReadsOpenFiles || b.job.Installed // which has the rights
	if b.unknown == nil && !b.job.Installed {
		for _, problem := range jobProblems {
			delete(s.state.Problems, problem) // which is not saved
		}
	}
	// That the photos wait for space is told in another way. A backup that is overdue still
	// counts, and so does one that has failed since, before it got as far as to the photos.
	if key := engine.FolderProblem + s.photosFolder(); s.state.Problems[key].Kind == restic.PhotosIncomplete.String() && s.photosWaitForSpace() {
		delete(s.state.Problems, key) // which is not saved
	}
	if p := s.state.Problems[engine.AccessProblem]; p.Kind == restic.WaitsForAccess.String() && !s.awaitsAccess() {
		p.Kind = restic.NoFullAccess.String() // which is not saved, as the copy that runs soon finds out
		s.state.Problems[engine.AccessProblem] = p
	}
	issues := alerter.Issues()
	for _, found := range s.found(alerter, b) {
		// A backup may have failed for the same reason since.
		if !slices.ContainsFunc(issues, func(i alert.Issue) bool { return i.Cause == found.Cause }) {
			issues = append(issues, found)
		}
	}
	return issues
}

// found returns what was wrong when the copy that runs looked at the backups, which was
// when it started. The next backup that succeeds shows that it is solved.
func (s *session) found(alerter *alert.Alerter, b background) []alert.Issue {
	if !b.running || b.holder.Since.IsZero() || s.succeededSince(b.holder.Since) {
		return nil
	}
	var found []alert.Issue
	const why = "The log tells more: "
	switch kind := b.holder.Repository; kind {
	case "", datadir.RepositoryOpened, restic.CannotStart.String(), restic.Offline.String(): // see openInTime and startedOffline
	default:
		found = append(found, alerter.Issue(engine.ProblemNamed(kind), state.Problem{Since: b.holder.Since, Kind: kind, Text: why + s.dir.Log()}))
	}
	if b.holder.NoShare {
		found = append(found, alert.Issue{Code: "share", Title: "a network share cannot be opened", Since: b.holder.Since,
			Todo: strings.TrimPrefix(shareAdvice, "What to do: "), Message: alert.Indent(why + s.dir.Log()), Cause: "share"})
	}
	return found
}

// startedOffline is a note, and no problem, as a network often comes a little later. What
// stays away becomes one of issues.
func (s *session) startedOffline(b background, issues []alert.Issue) string {
	offline := restic.Offline.String()
	if !b.running || b.holder.Repository != offline || b.holder.Since.IsZero() || s.succeededSince(b.holder.Since) ||
		slices.ContainsFunc(issues, func(i alert.Issue) bool { return i.Code == offline }) {
		return ""
	}
	return "The backup storage could not be reached when Rootcellar started. It keeps trying."
}

func (s *session) succeededSince(t time.Time) bool {
	return slices.ContainsFunc(s.cfg.Folders, func(f config.Folder) bool { return s.state.Folders[f.Path].LastSuccess.After(t) })
}

// lacksMailPassword tells whether the copy that runs has said so.
func (s *session) lacksMailPassword(b background) bool {
	return b.running && b.holder.NoMail && s.cfg.Alert.MailTo != "" && s.cfg.Alert.SMTPUser != ""
}

// mailError is why the last mail was not sent, if that still matters.
func (s *session) mailError() (e state.MailError, failed bool) {
	e = s.state.MailError
	return e, e.Text != "" && s.cfg.Alert.MailTo != ""
}

// maybeSolved tells whether an issue is from before the backup that runs now, and no
// problem until that has ended. runs tells whether there is one.
func maybeSolved(i alert.Issue, runs bool) bool { return runs && i.Retried && i.Message != "" }

// unfinished tells whether the newest backup of a folder has neither succeeded nor
// failed.
func unfinished(f state.FolderState) bool {
	return f.LastAttempt.After(f.NoSuccessSince) && f.LastAttempt.After(f.Failures.At)
}

// sayOwnFiles tells that leaveOut leaves out our own files in folder, if they are there,
// as no rule in the configuration says so.
func (c *call) sayOwnFiles(folder string) {
	if c.holdsOwnFiles(folder) {
		c.say("  Left out besides your exclude rules: %s,\n  which holds the keys of Rootcellar", c.dir)
	}
}

func (c *call) holdsOwnFiles(folder string) bool {
	_, inside := paths.Rel(paths.Resolve(folder), paths.Resolve(string(c.dir)))
	return inside
}

// progressText tells how far a backup is, on indented lines.
func progressText(r progress.Report) string {
	done, speed, left, _ := progressParts(r)
	text := "  " + done
	if speed != "" {
		text += "\n  Speed: " + speed
	}
	if left != "" {
		text += "\n  Time left: " + left
	}
	return text
}

// progressParts has what progressText tells. speed and left are "" if there is nothing to
// say, and percent is -1 until everything is counted.
func progressParts(r progress.Report) (done, speed, left string, percent int) {
	percent = -1
	if r.Counted {
		percent = 100
		if r.TotalBytes > 0 {
			percent = int(100 * r.BytesDone / r.TotalBytes)
		}
		done = fmt.Sprintf("Done: %s of %s, and %d of %s (%d%%)", size(r.BytesDone), size(r.TotalBytes), r.FilesDone, count(r.TotalFiles, "file"), percent)
	} else {
		done = fmt.Sprintf("Done: %s and %s. Still counting: %s and %s found so far",
			size(r.BytesDone), count(r.FilesDone, "file"), size(r.TotalBytes), count(r.TotalFiles, "file"))
	}
	if r.SpeedKnown && r.Speed == 0 && r.FileSpeed == 0 {
		speed = "no progress in the last minute"
	} else if r.SpeedKnown {
		speed = fmt.Sprintf("%s/s, %s, with the unchanged files that it only looks at", size(r.Speed), filesPerSecond(r.FileSpeed))
	}
	if d, ok := r.Left(); ok {
		left = "about " + duration(d)
	} else if r.Counted && r.TotalBytes > 0 {
		left = "not known yet"
	}
	return done, speed, left, percent
}

// filesPerSecond has a decimal only where it says something.
func filesPerSecond(n float64) string {
	if n < 10 {
		return fmt.Sprintf("%.1f files/s", n)
	}
	return fmt.Sprintf("%.0f files/s", n)
}

// runningText tells how long a backup has run, on indented lines.
func runningText(started, now time.Time) string {
	const format = timeFormat + ":05"
	text := fmt.Sprintf("  A backup is running since %s\n  Time now: %s", started.Local().Format(format), now.Local().Format(format))
	if ran := now.Round(0).Sub(started.Round(0)).Round(time.Second); ran >= 0 { // or the clock was set back
		text += fmt.Sprintf("\n  Running for: %s", ran)
	}
	return text
}

// trafficText tells what goes over the network, on indented lines.
func trafficText(t progress.Traffic) string {
	text := ""
	if t.SpeedKnown {
		text = fmt.Sprintf("  Throughput: %s/s\n", size(t.Speed))
	}
	return text + fmt.Sprintf("  Connections: %d", t.Connections)
}

// duration returns d as people say it.
func duration(d time.Duration) string {
	minutes := int(d.Round(time.Minute).Minutes())
	switch {
	case minutes < 1:
		return "1 minute"
	case minutes < 60:
		return count(minutes, "minute")
	case minutes < 10*60 && minutes%60 != 0:
		return count(minutes/60, "hour") + " and " + count(minutes%60, "minute")
	case minutes < 48*60:
		return count((minutes+30)/60, "hour")
	}
	return count((minutes+12*60)/(24*60), "day")
}

// sayIssues writes the issues about one folder, or those about none. runs tells
// whether a backup is running that may solve them.
func (c *call) sayIssues(issues []alert.Issue, folder string, runs bool) {
	for _, i := range issues {
		if i.Folder != folder {
			continue
		}
		label := "Details:"
		if i.Retried {
			label = "Status from previous backup attempt:"
		}
		if maybeSolved(i, runs) {
			c.say("  %s\n  %s\n%s", label, i.Title, i.Message)
			continue
		}
		c.say("  PROBLEM since %s: %s", i.Since.Local().Format(timeFormat), i.Title)
		c.say("  What to do: %s", i.Todo)
		if i.Message != "" {
			c.say("  %s\n%s", label, i.Message)
		}
	}
}

func lastTime(t, now time.Time) string {
	if t.IsZero() {
		return "never"
	}
	text := t.Local().Format(timeFormat)
	if since := ago(t, now); since != "" {
		text += " (" + since + ")"
	}
	return text
}

// ago tells how long before now t was, or is "" if it was not, as when the clock was set
// back.
func ago(t, now time.Time) string {
	switch age := now.Sub(t); {
	case age < 0:
		return ""
	case age < 2*time.Minute:
		return "just now"
	case age < 2*time.Hour:
		return fmt.Sprintf("%d minutes ago", int(age.Minutes()))
	case age < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(age.Hours()))
	default:
		return fmt.Sprintf("%d days ago", int(age.Hours()/24))
	}
}
