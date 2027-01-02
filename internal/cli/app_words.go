// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
)

var (
	// bareCommand is a command in the texts that mails and the command line have too. A terminal
	// may not know the name rootcellar on its own.
	bareCommand = regexp.MustCompile(`"rootcellar ([^"]+)"`)
	// runningCommand names what somebody has started, and nobody should type it.
	runningCommand = regexp.MustCompile(`\("rootcellar ([^"]+)"\)`)
	// onPage is for what the window can do itself.
	onPage = strings.NewReplacer(
		`Then run "rootcellar start"`, `Then press Start`,
		`Start it with "rootcellar start".`, `Press Start to start it.`,
		`To ask now, run "rootcellar backup photos"`, `To ask now, press Back up now`,
		`Exclude those in the configuration,`, `Leave those out on the page `+changePage+`,`,
		`exclude them in the configuration`, `exclude them on the page `+changePage,
		`to exclude in the configuration, and restart in the same way`, `to what is excluded, on the page `+changePage,
		`To include them all, set cloud_files to true in the configuration.`, `To include them all, turn on `+cloudSwitch+` on the page `+changePage+`.`,
		`set enabled to true under photos in the configuration.`, `turn on `+photosSwitch+` on the page `+changePage+`.`,
		`set a lower keep_free for photos in the configuration`, `set a lower limit for the photos on the page `+changePage,
		`cloud_files is true, so files`, `Files`,
		`To leave them out, set cloud_files to false in the configuration.`, `To exclude them, turn off `+cloudSwitch+` on the page `+changePage+`.`,
		`Set cloud_files to false in the configuration to leave them out,`, `Turn off `+cloudSwitch+` on the page `+changePage+` to exclude them,`,
	)
)

// What texts.js calls the button for the page about folders, and the switches on it for files
// that are only in the cloud and for the Photos library.
const (
	changePage   = `"Backup settings…"`
	cloudSwitch  = `"Back them up too"`
	photosSwitch = `"Back up the Photos library"`
)

// inWindow is a text from the command line for the window: what it can do itself has the name
// of its button, and each command is written as it works on this computer.
func (a *App) inWindow(c *call, text string) string {
	if !strings.Contains(text, "rootcellar ") && !strings.Contains(text, "configuration") {
		return text
	}
	text = runningCommand.ReplaceAllString(onPage.Replace(text), `("$1")`)
	return bareCommand.ReplaceAllStringFunc(text, func(found string) string {
		rest := bareCommand.FindStringSubmatch(found)[1]
		return "“" + a.command(c, rest) + "”" // as the command may have the other quotes in it
	})
}

// shown makes *err one for the window. Without a command in it, it stays what it is.
func (a *App) shown(err *error) {
	if *err == nil {
		return
	}
	c, callErr := a.call(context.Background())
	if callErr != nil {
		return
	}
	e := *Explain(*err)
	text, do := a.inWindow(c, e.Text), a.inWindow(c, e.Do)
	if text != e.Text || do != e.Do {
		e.Text, e.Do = text, do
		*err = &e
	}
}

// todo is what to do about an issue, and the button for it, or "".
func (l *look) todo(i alert.Issue, b background) (do, fix string) {
	ours := b.job.Installed
	switch {
	case i.Code == restic.NoFullAccess.String() && ours:
		return "Files that macOS keeps from Rootcellar are not backed up, such as those of Mail, Messages and Safari, and maybe those in Documents and Desktop. Press Give access to change that.", "access"
	case i.Code == restic.WaitsForAccess.String() && ours:
		return "Nothing is backed up yet. Press Give access to let Rootcellar read all your files, or to back up without that.", "access"
	case i.Code == restic.SourceMissing.String() && !l.c.isPhotos(i.Folder):
		return "If it is on a disk, connect the disk. If it was deleted by mistake, restore it from a backup. If it was moved or renamed, press " + changePage + ", add it where it is now, and remove this one. If you no longer need it, remove it there.", ""
	case i.Code == restic.SourceExcluded.String() && !l.c.isPhotos(i.Folder):
		return "Press " + changePage + ", and remove the rule that excludes everything, or the folder. If its files are only in the cloud, ask OneDrive or iCloud to always keep them on this computer, or choose on that page to back them up too.", ""
	case !strings.Contains(i.Todo, alert.StartAgain):
		return i.Todo, ""
	case ours && b.running && b.holder.Hosted:
		return strings.Replace(i.Todo, alert.StartAgain, " Then press Restart.", 1), "restart"
	}
	return strings.Replace(i.Todo, alert.StartAgain, " Then stop Rootcellar, and start it again.", 1), ""
}

// readVersion is the version of the program at tool, as it was when the file was read.
type readVersion struct {
	file    os.FileInfo
	version string
}

// toolVersion is the version of the command beside this program, or "". The window asks all the
// time, and the file is large, so it is only read when it has changed.
func (a *App) toolVersion() string {
	info, err := os.Stat(a.tool)
	if err != nil {
		return ""
	}
	if old := a.read.file; old == nil || !os.SameFile(old, info) || !old.ModTime().Equal(info.ModTime()) || old.Size() != info.Size() {
		a.read = readVersion{info, a.versionOf(a.tool)}
	}
	return a.read.version
}

// version tells if the copy that runs is another version than the command beside this program,
// which Install puts in its place. Both are what Go has written in the program. The number of
// the app is of another kind.
func (l *look) version(b background) {
	runs := b.holder.Version
	if !b.running || l.tool == "" || b.orphan() { // to install it again solves both
		return
	}
	if runs == "" && b.holder.Config == "" {
		return // it is starting, and tells both at the same time
	}
	own := l.toolVersion()
	if runs != "" && (own == "" || own == runs) {
		return
	}
	both := fmt.Sprintf("It is %s, and this window belongs to %s.", service.VersionInWords(runs), service.VersionInWords(own))
	older := runs == "" || service.Newer(own, runs)
	switch {
	case older && !b.holder.Hosted: // where a person must stop it, which is told already
		l.note("older-in-window", "The Rootcellar that somebody has started in a window is an older version than this one.")
	case older:
		if runs == "" {
			both = "It is so old that it cannot tell which version it is."
		}
		do, fix := both+" Press Update…, and this one makes the backups from then on.", "update"
		if !b.job.Installed || !l.installs(l.c) {
			do, fix = both+" To let this one make the backups: "+l.installAdvice(l.c), ""
		}
		l.wrong(Problem{Code: "older-version", Title: "An older version of Rootcellar makes your backups", Do: do, Fix: fix}, "older-version")
	case service.Newer(runs, own):
		where := "Download the newest version to have it here too."
		if b.job.App != "" {
			where = "Quit this one, and open " + b.job.App + " instead."
		}
		l.note("newer-version-runs", "A newer version of Rootcellar makes your backups. "+both+" "+where)
	default:
		l.note("other-version-runs", fmt.Sprintf("Another version of Rootcellar makes your backups: %s. This window belongs to %s.", runs, own))
	}
}
