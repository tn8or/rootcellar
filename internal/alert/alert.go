// SPDX-License-Identifier: MPL-2.0

// Package alert sends mail about problems that need action: one when a problem
// starts, and one when it is solved.
//
// There are three kinds of problems. The engine reports what the user must act on,
// such as a rejected login, and that is mailed at once. What has not succeeded for
// too long, which can be the backup of a folder or a part of the upkeep, is found by
// looking at the state, and so are files that could not be read for days.
package alert

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/state"
)

const (
	day = 24 * time.Hour

	filesFailFor = 3 * day // before there is a mail about them
	filesEvery   = day     // the shortest time between two mails about one folder
	filesListed  = 20

	// solvedTogether is how long the news about a folder that is backed up again
	// waits for the other folders, which may be tried a little later.
	solvedTogether = time.Hour

	sendTimeout = 30 * time.Second

	// These begin the keys in State.Problems for what the engine has no events
	// about. The path of a folder follows.
	filesProblem   = "files:"   // some files cannot be read
	staleProblem   = "stale:"   // no backup for too long
	overdueProblem = "overdue:" // the same for upkeep, with its name instead of a path
)

// sendAgainAfter has the waits after the first, second and later failures in a row
// to send mail. The first is tried again at the next Flush. As Flush
// is called every minute, the longest is in effect 15 minutes.
var sendAgainAfter = []time.Duration{0, 2 * time.Minute, 5 * time.Minute, 14 * time.Minute}

// Mailer sends one mail in plain text.
type Mailer interface {
	Send(ctx context.Context, subject, body string) error
}

// Alerter decides when to send mail. It keeps what it knows in State.Problems.
// All fields must be set. Only one of its methods may run at a time.
type Alerter struct {
	State    *state.State
	Cfg      config.Alert
	Folders  []config.Folder // all that are backed up; problems with others are dropped
	Mail     Mailer
	Now      func() time.Time
	Host     string // the name of this computer in the mails
	MacJob   bool   // whether the problems are those of the background job on a Mac
	AllFiles bool   // whether Issues lists every file that cannot be read
	Photos   string // the folder that stands for the Photos library, which has a name of its own; or ""
	// ReadsOpenFiles means that the backups are to be made from shadow copies, which have
	// the files that programs keep locked. Whether one was, is in the state.
	ReadsOpenFiles bool
	// CloudFiles means that files that are only in the cloud are to be backed up too.
	CloudFiles bool
	// OnlyOnMains means that no backup is made by itself while the computer runs on its battery.
	OnlyOnMains bool

	failures    int       // to send, in a row
	lastFailure time.Time // when that Flush began
}

// now returns the wall-clock time, as the times are compared after a restart.
func (a *Alerter) now() time.Time { return a.Now().Round(0) }

// Report records an event from the engine, which saves the state afterwards.
func (a *Alerter) Report(ev engine.Event) {
	if ev.Solved {
		a.solve(ev.Problem, a.now())
		return
	}
	p, known := a.State.Problems[ev.Problem]
	if !known {
		p.Since = a.now()
	}
	p.Kind, p.Text = ev.Kind.String(), shorten(ev.Text)
	a.store(ev.Problem, p)
}

func (a *Alerter) store(problem string, p state.Problem) {
	if a.State.Problems == nil {
		a.State.Problems = map[string]state.Problem{}
	}
	a.State.Problems[problem] = p
}

// solve closes a problem. If it comes back it is a new one. The user is only told
// if there was a mail about it.
func (a *Alerter) solve(problem string, now time.Time) {
	p := a.State.Problems[problem]
	delete(a.State.Problems, problem)
	if p.MailedAt.IsZero() {
		return
	}
	p.Solved = now
	if a.State.Solved == nil {
		a.State.Solved = map[string]state.Problem{}
	}
	a.State.Solved[problem] = p
}

// Flush sends one mail about everything that is due, if there is anything. After
// an error it tries again at a later call, so being offline does no harm. The state has
// the error until a mail is sent.
//
// It changes the state but does not save it. The caller must do that after every
// call, or the same mail is sent again after a restart.
func (a *Alerter) Flush(ctx context.Context) error {
	if a.Cfg.MailTo == "" || a.Cfg.SMTPHost == "" {
		return nil
	}
	now := a.now()
	a.tidy(now)
	due := slices.Concat(a.dueAtOnce(now), a.dueOverdue(now), a.dueFiles(now), a.dueSolved(now))
	if e := &a.State.MailError; e.Text != "" {
		// Solved may have something that waits for more to be solved.
		e.NoneWaiting = len(due) == 0 && len(a.State.Solved) == 0
	}
	if len(due) == 0 || a.waiting(now) {
		return nil
	}
	slices.SortFunc(due, func(x, y notice) int {
		return cmp.Or(cmp.Compare(x.order, y.order), cmp.Compare(x.problem, y.problem))
	})

	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if err := a.Mail.Send(ctx, a.subject(due), a.body(due)); err != nil {
		a.failures++
		a.lastFailure = now
		a.State.MailError = state.MailError{At: now, Text: clean(shorten(err.Error()))}
		return fmt.Errorf("the mail was not sent: %w", err)
	}
	a.failures = 0
	a.State.MailError = state.MailError{}
	for _, n := range due {
		n.sent()
	}
	return nil
}

// waiting tells whether it is too early to try again after a failure.
func (a *Alerter) waiting(now time.Time) bool {
	if a.failures == 0 || a.lastFailure.After(now) { // or the clock was set back
		return false
	}
	return now.Sub(a.lastFailure) < sendAgainAfter[min(a.failures, len(sendAgainAfter))-1]
}

// tidy drops the problems of folders that are no longer backed up, and moves times
// from before the clock was set back to now.
func (a *Alerter) tidy(now time.Time) {
	for _, problems := range []map[string]state.Problem{a.State.Problems, a.State.Solved} {
		for key, p := range problems {
			if path := folderOf(key); path != "" && !a.backsUp(path) {
				delete(problems, key)
				continue
			}
			p.Since, p.MailedAt, p.Solved = earliest(p.Since, now), earliest(p.MailedAt, now), earliest(p.Solved, now)
			problems[key] = p
		}
	}
}

// folderOf returns the path of the folder that a problem is about, or "".
func folderOf(problem string) string {
	for _, prefix := range []string{engine.FolderProblem, filesProblem, staleProblem} {
		if path, ok := strings.CutPrefix(problem, prefix); ok {
			return path
		}
	}
	return ""
}

func (a *Alerter) backsUp(path string) bool {
	return slices.ContainsFunc(a.Folders, func(f config.Folder) bool { return f.Path == path })
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// The order of the notices in a mail. The first one gives it its subject.
const (
	orderDamage = iota
	orderAtOnce
	orderOther
	orderSolved
)

// notice is one part of a mail.
type notice struct {
	problem string // for a fixed order
	order   int
	title   string
	text    string
	sent    func() // records in the state that the mail was sent
}

// dueAtOnce returns the notices about what the engine has reported and the user must
// act on, some of it only when it has lasted. Each kind is mailed once while a problem is
// open.
func (a *Alerter) dueAtOnce(now time.Time) []notice {
	var due []notice
	for key, p := range a.State.Problems {
		e := a.explain(key, p.Kind)
		if !e.atOnce || now.Sub(p.Since) < e.after || slices.Contains(p.Mailed, p.Kind) {
			continue
		}
		order := orderAtOnce
		if key == engine.DamageProblem {
			order = orderDamage
		}
		due = append(due, notice{
			problem: key, order: order, title: e.title,
			text: fmt.Sprintf("%s.\n\nWhat happened: %s\n\nSince: %s\nLast successful backup: %s\n\nWhat to do: %s\n\nTechnical message:\n%s\n",
				sentence(e.title), e.happened, date(p.Since, now), a.lastBackup(folderOf(key), now), e.todo, Indent(p.Text)),
			sent: func() {
				p.MailedAt = now
				p.Mailed = append(slices.Clone(p.Mailed), p.Kind)
				a.store(key, p)
			},
		})
	}
	return due
}

// lastBackup writes when the folder with this path was last backed up, or any
// folder if path is "".
func (a *Alerter) lastBackup(path string, now time.Time) string {
	var last time.Time
	for _, f := range a.Folders {
		if at := a.State.Folders[f.Path].LastSuccess; (path == "" || f.Path == path) && at.After(last) {
			last = at
		}
	}
	return dateOrNone(last, now)
}

// dueSolved returns the notices about problems that are solved.
func (a *Alerter) dueSolved(now time.Time) []notice {
	overdue := false // with a mail, and still open
	for key, p := range a.State.Problems {
		overdue = overdue || isOverdue(key) && !p.MailedAt.IsZero()
	}
	var due []notice
	for key, p := range a.State.Solved {
		if key == engine.DamageProblem {
			due = append(due, a.cleanupResumed(p, now))
			continue
		}
		if isOverdue(key) && overdue && now.Sub(p.Solved) < solvedTogether {
			continue
		}
		var titles []string
		switch {
		case isOverdue(key):
			titles = append(titles, a.overdueTitle([]string{key}))
		case strings.HasPrefix(key, filesProblem):
			titles = append(titles, a.filesTitle(folderOf(key)))
		default:
			for _, kind := range p.Mailed {
				titles = append(titles, a.explain(key, kind).title)
			}
		}
		title := strings.Join(titles, " and ")
		due = append(due, notice{
			problem: key, order: orderSolved, title: "solved: " + title,
			text: fmt.Sprintf("Solved: %s.\n\nIt began on %s and was solved by %s. You do not need to do anything.\n",
				title, date(p.Since, now), date(p.Solved, now)),
			sent: func() { delete(a.State.Solved, key) },
		})
	}
	return due
}

// cleanupResumed is the notice that the cleanup runs again after damage, p. Only a
// person can start it, and nothing shows for certain that the damage is gone.
func (a *Alerter) cleanupResumed(p state.Problem, now time.Time) notice {
	const title = "the cleanup of the backups was started again"
	result := "Some files may still not be possible to restore."
	if at := a.State.CheckedAll; !at.IsZero() {
		result = fmt.Sprintf("Before that, a check read all data on %s and found no damage.", dateOrNone(at, now))
	}
	return notice{
		problem: engine.DamageProblem, order: orderSolved, title: title,
		text: fmt.Sprintf("%s.\n\nOn %s, a person started it. It was paused because of the damage that was found on %s. This message only says that old backups are removed again. %s\n",
			sentence(title), date(p.Solved, now), date(p.Since, now), result),
		sent: func() { delete(a.State.Solved, engine.DamageProblem) },
	}
}

// folder is what a folder is called in a sentence.
func (a *Alerter) folder(path string) string {
	if path != "" && path == a.Photos {
		return "the Photos library"
	}
	return "the folder " + quote(path)
}

func (a *Alerter) filesTitle(path string) string {
	return "some files in " + a.folder(path) + " cannot be read"
}

const cloudTodo = "If the files are only in the cloud, check that this computer is online, signed in to iCloud, OneDrive or Dropbox, and has room for them. "

// filesTodo is what to do about files in folder that cannot be read. In a shadow copy, no
// program keeps them open.
func (a *Alerter) filesTodo(folder string) string {
	if folder == a.Photos {
		return "See if Photos can open them. Rootcellar tries again at each backup of the photos."
	}
	if a.MacJob { // no shadow copies, and an open file can be read
		todo := "Check that you can open the files yourself. Some of them belong to macOS, which keeps them closed to every program, " +
			"also with Full Disk Access. Exclude those in the configuration, and others that you do not need in the backup."
		if a.CloudFiles {
			todo = cloudTodo + todo
		}
		return todo
	}
	todo := "Check that Rootcellar is allowed to read the files."
	if !a.readsOpenFiles(folder) {
		todo = "Close the programs that use the files, and check that Rootcellar is allowed to read them."
	}
	todo += " If you do not need them in the backup, exclude them in the configuration."
	// Windows fetches nothing for a shadow copy, and nothing for a service.
	if a.CloudFiles && !a.ReadsOpenFiles {
		todo = cloudTodo + "For other files: " + todo
	}
	if a.CloudFiles && a.ReadsOpenFiles {
		todo = "Files that are only in the cloud cannot be fetched by Rootcellar when it runs in the background on Windows. " +
			"Set cloud_files to false in the configuration to leave them out, or let OneDrive or Dropbox always keep them on this computer. For other files: " + todo
	}
	return todo
}

// readsOpenFiles tells whether the newest backup of folder read from a shadow copy.
func (a *Alerter) readsOpenFiles(folder string) bool {
	return a.ReadsOpenFiles && a.State.Folders[folder].Shadowed
}

var appData = regexp.MustCompile(`(?i)^[a-z]:\\Users\\[^\\]+\\AppData\\`)

// lockedByProgram tells whether path is where programs on Windows keep their own files. They
// keep some locked all the time, and a person can do nothing about it, so there is no mail
// about them. If the newest backup of the folder read from a shadow copy, that is not why a
// file cannot be read.
func (a *Alerter) lockedByProgram(folder, path string) bool {
	return !a.readsOpenFiles(folder) && appData.MatchString(path)
}

// dueFiles returns the notices about files that could not be read for days, one
// for each folder.
func (a *Alerter) dueFiles(now time.Time) []notice {
	var due []notice
	for _, f := range a.Folders {
		key := filesProblem + f.Path
		title := a.filesTitle(f.Path)
		p, mailed := a.State.Problems[key]

		failing := a.State.Folders[f.Path].FailingFiles
		since := now
		var old, added []string // in the last mail or not
		for _, path := range slices.Sorted(maps.Keys(failing)) {
			switch {
			case a.lockedByProgram(f.Path, path): // Issues tells about these
				continue
			case slices.Contains(p.Mailed, path):
				old = append(old, path)
			case now.Sub(failing[path]) >= filesFailFor:
				added = append(added, path)
			default:
				continue
			}
			since = earliest(since, failing[path])
		}
		if mailed { // one that can be read again starts over
			p.Mailed = old
			a.State.Problems[key] = p
		}
		switch {
		case mailed && len(old)+len(added) == 0:
			a.solve(key, now)
			continue
		case len(added) == 0, mailed && now.Sub(p.MailedAt) < filesEvery:
			continue
		}

		paths, rest := append(added, old...), "folder"
		if f.Path == a.Photos {
			rest = "library"
		}
		var list strings.Builder
		for _, path := range paths[:min(len(paths), filesListed)] {
			if f.Path == a.Photos { // which is a folder only to us
				path = strings.TrimPrefix(path, f.Path+string(filepath.Separator))
			}
			list.WriteString("  " + clean(path) + "\n")
		}
		if more := len(paths) - filesListed; more > 0 {
			fmt.Fprintf(&list, "  and %d more\n", more)
		}
		if all := a.State.Folders[f.Path].Unreadable; all > len(failing) {
			fmt.Fprintf(&list, "The newest backup could not read %d files. Rootcellar only keeps a list of %d of them.\n", all, len(failing))
		}
		due = append(due, notice{
			problem: key, order: orderOther, title: title,
			text: fmt.Sprintf("%s.\n\nWhat happened: These files have failed for at least 3 days, so the backups do not have their newest content. The rest of the %s is backed up.\n\n"+
				"Since: %s\n\nWhat to do: %s\n\nFiles:\n%s",
				sentence(title), rest, date(since, now), a.filesTodo(f.Path), &list),
			sent: func() {
				a.store(key, state.Problem{Since: since, MailedAt: now, Mailed: paths})
			},
		})
	}
	return due
}

func (a *Alerter) subject(due []notice) string {
	subject := "Rootcellar on " + clean(a.Host) + ": " + due[0].title
	if len(due) > 1 {
		subject += fmt.Sprintf(", and %d more", len(due)-1)
	}
	return subject
}

func (a *Alerter) body(due []notice) string {
	texts := []string{"This is a message from Rootcellar, which backs up the computer " + quote(a.Host) + ".\n"}
	for _, n := range due {
		texts = append(texts, n.text)
	}
	return strings.Join(texts, "\n")
}

// date writes t in the time zone of now.
func date(t, now time.Time) string {
	return t.In(now.Location()).Format("Monday 2 January 2006 at 15:04")
}

// dateOrNone is date for a time that may be zero, or from before the clock was set
// back.
func dateOrNone(t, now time.Time) string {
	if t.IsZero() {
		return "none yet"
	}
	return date(earliest(t, now), now)
}

// sentence returns s with a capital first letter.
func sentence(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}

// quote does not escape anything, as that would make Windows paths hard to read.
func quote(name string) string { return `"` + clean(name) + `"` }

// Clean makes a name from a disk fit for a line of text, as it is in the titles of issues.
func Clean(name string) string { return clean(name) }

// clean makes s one line of valid UTF-8, without characters that change how the
// text around it is shown.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control) {
			return ' '
		}
		return r
	}, s)
}

// Indent sets a message apart, so that no line in it looks like one of ours.
func Indent(text string) string {
	var lines []string
	for line := range strings.Lines(text) {
		lines = append(lines, "  "+clean(strings.TrimRight(line, "\r\n")))
	}
	return strings.Join(lines, "\n")
}

// shorten keeps the first and last lines of a message from restic, which may be
// about thousands of files. The secrets were removed from it before.
func shorten(text string) string {
	const keep, longest = 10, 500 // lines at each end, and characters
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) > 2*keep {
		lines = slices.Concat(lines[:keep], []string{"..."}, lines[len(lines)-keep:])
	}
	for i, line := range lines {
		lines[i] = truncate(line, longest)
	}
	return strings.Join(lines, "\n")
}

// truncate cuts s to a number of characters.
func truncate(s string, longest int) string {
	if r := []rune(s); len(r) > longest {
		return string(r[:longest]) + "..."
	}
	return s
}
