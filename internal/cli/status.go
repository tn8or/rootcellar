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
` + cloudWarning + `
To leave them out, set cloud_files to false in the configuration.`
	}
	return `Files that are only in the cloud, as OneDrive, iCloud and Dropbox can keep them, are
not in the backups. To include them all, set cloud_files to true in the configuration.
` + cloudWarning
}

func (c *call) status() error {
	if _, err := c.loadConfig(); err != nil && !errors.Is(err, errNotSetUp) {
		// Nothing else tells this about the background job, as it knows nobody to mail.
		if holder, held := c.dir.Holder(); held && holder.Command == "run" && holder.Config != "" {
			return notedError{err, "Rootcellar is running, and goes on with the configuration as it was before. When you have\ncorrected this, " + lower(restart(holder)) + "."}
		}
		return notedError{err, "No backups are made until this is solved, and there is no mail about it."}
	}
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	now := time.Now()
	holder, held := c.dir.Holder()
	running := held && holder.Command == "run"
	job, other, unknown := c.job()
	if unknown != nil || other != "" {
		job = service.Status{} // the rest can still be told
	}
	const stopped = `Rootcellar is installed, but stopped, so nothing is backed up by itself. Start it with "rootcellar start".`
	const soon = `Rootcellar has not started yet. It starts by itself a few minutes after the computer does. To start it now, run "rootcellar start".`
	const starting = "Rootcellar has started in the background, but does not back up yet. If this does not change within a minute, the log tells why:\n\n  %s"
	switch {
	case running && holder.Config != "" && holder.Config != s.version:
		c.say("Rootcellar is running, but with an older configuration than the one in\n%s. %s, or the changes are not used.", c.dir.Config(), restart(holder))
	case running && !holder.Hosted && job.Running:
		c.say("Rootcellar is running in a window. The background job cannot start until you stop it there.")
	case running && waitsToStart(holder):
		c.say("Rootcellar runs in the background, but cannot start the backups. What is wrong is told below.")
	case running && holder.Hosted && unknown == nil:
		c.say("Rootcellar runs in the background.")
	case running && !holder.Hosted:
		c.say("Rootcellar runs in a window, and not in the background, so it stops when that is closed.")
	case running:
		c.say("Rootcellar is running.")
	case !held && job.Running:
		c.say(starting, c.jobLog())
	case !held && job.Soon:
		c.say(soon)
	case !held && job.Installed:
		c.say(stopped)
	case !held && unknown != nil: // which is told below
	case !held:
		c.say(`Rootcellar is not running, so nothing is backed up by itself. Start it with "rootcellar run".`)
	default:
		c.say(`Rootcellar is busy with another command ("%s").`, holder.Command)
		if job.Running {
			c.say(starting, c.jobLog())
		} else if job.Soon {
			c.say(soon)
		} else if job.Installed {
			c.say(stopped)
		}
	}

	c.say("%s", versionText(c.Version, holder, running))
	if unknown != nil {
		c.say("Rootcellar cannot tell whether it runs in the background: %v", unknown)
	} else if other != "" {
		c.say("The background job on this computer backs up another setup, with the data folder %s", other)
	}

	alerter := s.alerter()
	alerter.AllFiles = c.files
	alerter.MacJob = onMac && job.Installed
	alerter.ReadsOpenFiles = alerter.ReadsOpenFiles || job.Installed // which has the rights
	if unknown == nil && !job.Installed {
		for _, problem := range jobProblems {
			delete(s.state.Problems, problem) // which is not saved
		}
	}
	if c.photosWaitForSpace() { // which is told in another way. A backup that is overdue still counts
		delete(s.state.Problems, engine.FolderProblem+c.photosFolder()) // which is not saved
	}
	issues := alerter.Issues()
	anyRuns := false
	runsNow := ""             // the folder whose backup runs
	var queue []config.Folder // those that come after it
	if running || held && holder.Command == "backup" {
		runsNow = s.newestUnfinished()
	}
	if running { // and not one that only does what it was told
		queue = (&engine.Engine{Cfg: s.cfg, State: s.state}).Due(now)
		queue = slices.DeleteFunc(queue, func(f config.Folder) bool { return f.Path == runsNow })
	}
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
		if runsNow != "" && slices.ContainsFunc(queue, func(q config.Folder) bool { return q.Path == f.Path }) {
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
			if t, ok := progress.ReadTraffic(c.dir.Traffic(), st.LastAttempt, now); ok && working && s.cfg.Target.Host != "" {
				network = trafficText(t)
			}
			if st.Failures.Count+st.Failures.Offline > 0 {
				if st.LastSuccess.IsZero() {
					c.say("  No backup has been completed yet, this session will try to resume previous transfers if possible")
				} else {
					c.say("  This session will try to resume previous transfers if possible")
				}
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
	if s.state.CleanupPaused {
		c.say(`  Cleanup is paused, so nothing is deleted, until you run "rootcellar resume-cleanup".`)
		if at := s.state.CheckedAll; !at.IsZero() {
			c.say("  A check has read all data and found no damage: %s", lastTime(at, now))
		}
	}
	c.sayIssues(issues, "", anyRuns)
	if e := s.state.MailError; e.Text != "" && s.cfg.Alert.MailTo != "" {
		what, trying := "PROBLEM: a mail could not be sent on %s, so you may not have been told\nabout a problem.", " While Rootcellar runs, it keeps trying."
		if e.NoneWaiting {
			what, trying = "The last mail, on %s, could not be sent. No mail is waiting now,\nbut the next one may fail too.", ""
		}
		c.say("\n"+what+"\n  What to do: Check the settings for mail in %s, and run\n  \"rootcellar test-mail\".%s\n  Details:\n  %s",
			e.At.Local().Format(timeFormat), c.dir.Config(), trying, e.Text)
	}
	if warning := s.noMail(); warning != "" {
		c.say("\n%s", warning)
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
	began, done := st.LastSuccess, st.NoSuccessSince
	if began.IsZero() || done.Before(began) { // or the clock was set back
		return "  Last backup: " + lastTime(began, now)
	}
	took := "less than a minute"
	if d := done.Sub(began); d >= time.Minute {
		took = duration(d)
	}
	return fmt.Sprintf("  Last backup: done %s\n  It began %s, and took %s", lastTime(done, now), began.Local().Format(timeFormat), took)
}

func lower(s string) string { return strings.ToLower(s[:1]) + s[1:] }

// newestUnfinished returns the folder whose backup runs, if one does. Only one runs at a
// time, so the others that have not ended were stopped.
func (s *session) newestUnfinished() (path string) {
	var began time.Time
	for _, f := range s.cfg.Folders {
		if st := s.state.Folders[f.Path]; unfinished(st) && st.LastAttempt.After(began) {
			path, began = f.Path, st.LastAttempt
		}
	}
	return path
}

// unfinished tells whether the newest backup of a folder has neither succeeded nor
// failed.
func unfinished(f state.FolderState) bool {
	return f.LastAttempt.After(f.NoSuccessSince) && f.LastAttempt.After(f.Failures.At)
}

// sayOwnFiles tells that leaveOut leaves out our own files in folder, if they are there,
// as no rule in the configuration says so.
func (c *call) sayOwnFiles(folder string) {
	if _, inside := paths.Rel(paths.Resolve(folder), paths.Resolve(string(c.dir))); inside {
		c.say("  Left out besides your exclude rules: %s,\n  which holds the keys of Rootcellar", c.dir)
	}
}

// progressText tells how far a backup is, on indented lines.
func progressText(r progress.Report) string {
	var text string
	if r.Counted {
		percent := 100
		if r.TotalBytes > 0 {
			percent = int(100 * r.BytesDone / r.TotalBytes)
		}
		text = fmt.Sprintf("  Done: %s of %s, and %d of %s (%d%%)", size(r.BytesDone), size(r.TotalBytes), r.FilesDone, count(r.TotalFiles, "file"), percent)
	} else {
		text = fmt.Sprintf("  Done: %s and %s. Still counting: %s and %s found so far",
			size(r.BytesDone), count(r.FilesDone, "file"), size(r.TotalBytes), count(r.TotalFiles, "file"))
	}
	if r.SpeedKnown && r.Speed == 0 && r.FileSpeed == 0 {
		text += "\n  Speed: no progress in the last minute"
	} else if r.SpeedKnown {
		text += fmt.Sprintf("\n  Speed: %s/s, %s, with the unchanged files that it only looks at", size(r.Speed), filesPerSecond(r.FileSpeed))
	}
	if left, ok := r.Left(); ok {
		text += "\n  Time left: about " + duration(left)
	} else if r.Counted && r.TotalBytes > 0 {
		text += "\n  Time left: not known yet"
	}
	return text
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
		if runs && i.Retried && i.Message != "" { // it may be solved already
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
	switch age := now.Sub(t); {
	case age < 0: // the clock was set back
		return text
	case age < 2*time.Minute:
		return text + " (just now)"
	case age < 2*time.Hour:
		return fmt.Sprintf("%s (%d minutes ago)", text, int(age.Minutes()))
	case age < 48*time.Hour:
		return fmt.Sprintf("%s (%d hours ago)", text, int(age.Hours()))
	default:
		return fmt.Sprintf("%s (%d days ago)", text, int(age.Hours()/24))
	}
}
