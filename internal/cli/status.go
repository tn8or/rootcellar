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
	holder := c.dir.Holder()
	switch holder {
	case "run":
		c.say("Rootcellar is running.")
	case "":
		c.say(`Rootcellar is not running, so nothing is backed up by itself. Start it with "rootcellar run".`)
	default:
		c.say(`Rootcellar is busy with another command ("%s").`, holder)
	}

	issues := s.alerter().Issues()
	for _, f := range s.cfg.Folders {
		st := s.state.Folders[f.Path]
		c.say("\n%s\n  Last backup: %s", f.Path, lastTime(st.LastSuccess, now))
		if (holder == "run" || holder == "backup") && unfinished(st) {
			c.say("  A backup is running since %s.", st.LastAttempt.Local().Format(timeFormat))
		}
		c.sayIssues(issues, f.Path)
	}

	c.say("\nThe backup storage: %s\n  Last check for damage: %s\n  Last removal of old backups: %s",
		address(s.cfg.Target), lastTime(s.state.Check.LastSuccess, now), lastTime(s.state.Forget.LastSuccess, now))
	if s.state.CleanupPaused {
		c.say(`  Cleanup is paused, so nothing is deleted, until you run "rootcellar resume-cleanup".`)
	}
	c.sayIssues(issues, "")
	if s.cfg.Alert.MailTo == "" || s.cfg.Alert.SMTPHost == "" {
		c.say("\nNo mail is sent about problems, as alert.mail_to and alert.smtp_host are not both in the configuration.")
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
