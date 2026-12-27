// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"fmt"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/state"
)

const timeFormat = "2 January 2006 at 15:04"

func (c *call) status() error {
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	now := time.Now()
	holder, held := c.dir.Holder()
	running := held && holder.Command == "run"
	switch {
	case running && holder.Config != "" && holder.Config != s.version:
		c.say("Rootcellar is running, but with an older configuration than the one in\n%s. Stop it and restart it, or the changes are not used.", c.dir.Config())
	case running:
		c.say("Rootcellar is running.")
	case !held:
		c.say(`Rootcellar is not running, so nothing is backed up by itself. Start it with "rootcellar run".`)
	default:
		c.say(`Rootcellar is busy with another command ("%s").`, holder.Command)
	}

	issues := s.alerter().Issues()
	for _, f := range s.cfg.Folders {
		st := s.state.Folders[f.Path]
		c.say("\n%s\n  Last backup: %s", f.Path, lastTime(st.LastSuccess, now))
		if (running || held && holder.Command == "backup") && unfinished(st) {
			c.say("  A backup is running since %s.", st.LastAttempt.Local().Format(timeFormat))
		}
		c.sayIssues(issues, f.Path)
	}

	c.say("\nThe backup storage: %s\n  Last check for damage: %s\n  Last removal of old backups: %s",
		address(s.cfg.Target), lastTime(s.state.Check.LastSuccess, now), lastTime(s.state.Forget.LastSuccess, now))
	if s.state.CleanupPaused {
		c.say(`  Cleanup is paused, so nothing is deleted, until you run "rootcellar resume-cleanup".`)
		if at := s.state.CheckedAll; !at.IsZero() {
			c.say("  A check has read all data and found no damage: %s", lastTime(at, now))
		}
	}
	c.sayIssues(issues, "")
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

// unfinished tells whether the newest backup of a folder has neither succeeded nor
// failed.
func unfinished(f state.FolderState) bool {
	return f.LastAttempt.After(f.NoSuccessSince) && f.LastAttempt.After(f.Failures.At)
}

// sayIssues writes the issues about one folder, or those about none.
func (c *call) sayIssues(issues []alert.Issue, folder string) {
	for _, i := range issues {
		if i.Folder != folder {
			continue
		}
		c.say("  PROBLEM since %s: %s", i.Since.Local().Format(timeFormat), i.Title)
		c.say("  What to do: %s", i.Todo)
		if i.Message != "" {
			c.say("  Details:\n%s", i.Message)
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
