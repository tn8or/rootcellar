// SPDX-License-Identifier: MPL-2.0

// Package alert sends mail about problems that need action: one when a problem
// starts, and one when it is solved.
//
// What the user must act on is mailed at once. Other failures to back up are not
// mailed by themselves. They are the reason in a mail about the folders that have
// had no backup for too long.
package alert

import (
	"cmp"
	"context"
	"fmt"
	"maps"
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
	// about. The path of the folder follows.
	filesProblem = "files:" // some files cannot be read
	staleProblem = "stale:" // no backup for too long

	filesName = "files-unreadable" // as Problem.Kind
	staleName = "stale"
)

// sendAgainAfter has the waits after the first, second and later failures in a row
// to send mail. The first is tried again at the next Flush. The longest is shorter
// than the engine's 15 minutes when offline, as a mail about stale folders is only
// sent just after an attempt to back up.
var sendAgainAfter = []time.Duration{0, 2 * time.Minute, 4 * time.Minute, 14 * time.Minute}

// Mailer sends one mail in plain text.
type Mailer interface {
	Send(ctx context.Context, subject, body string) error
}

// Alerter decides when to send mail. It keeps what it knows in State.Problems.
// All fields must be set. Only one of its methods may run at a time.
type Alerter struct {
	State   *state.State
	Cfg     config.Alert
	Folders []config.Folder // all that are backed up; problems with others are dropped
	Mail    Mailer
	Now     func() time.Time
	Host    string // the name of this computer in the mails

	failures    int       // to send, in a row
	lastFailure time.Time // when that Flush began
}

// now returns the wall-clock time, as the times are compared after a restart.
func (a *Alerter) now() time.Time { return a.Now().Round(0) }

// Report records an event from the engine, which saves the state afterwards.
func (a *Alerter) Report(ev engine.Event) {
	p, known := a.State.Problems[ev.Problem]
	if ev.Solved {
		switch {
		case !known:
		case p.MailedAt.IsZero():
			delete(a.State.Problems, ev.Problem)
		default:
			p.Solved = a.now()
			a.State.Problems[ev.Problem] = p
		}
		return
	}
	if !known {
		p.Since = a.now()
	}
	p.Solved = time.Time{}
	// Damage is open until the user resumes the cleanup. A later failure, such as a
	// lost connection, must not hide it.
	if p.Kind != damagedName || !slices.Contains(a.State.Damage, ev.Problem) {
		p.Kind, p.Text = nameOf(ev.Kind), shorten(ev.Text)
	}
	a.store(ev.Problem, p)
}

// Flush sends one mail about everything that is due, if there is anything. After
// an error it tries again at a later call, so being offline does no harm.
//
// It changes the state but does not save it. The caller must do that after every
// call, or the same mail is sent again after a restart.
func (a *Alerter) Flush(ctx context.Context) error {
	if a.Cfg.MailTo == "" || a.Cfg.SMTPHost == "" {
		return nil
	}
	now := a.now()
	a.tidy(now)
	due := slices.Concat(a.dueProblems(now), a.dueStale(now), a.dueFiles(now))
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
		return fmt.Errorf("the mail was not sent: %w", err)
	}
	a.failures = 0
	for _, n := range due {
		n.sent()
	}
	return nil
}

func (a *Alerter) store(problem string, p state.Problem) {
	if a.State.Problems == nil {
		a.State.Problems = map[string]state.Problem{}
	}
	a.State.Problems[problem] = p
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
	for key, p := range a.State.Problems {
		if path, ok := folderOf(key); ok && !a.backsUp(path) {
			delete(a.State.Problems, key)
			continue
		}
		p.Since, p.MailedAt = earliest(p.Since, now), earliest(p.MailedAt, now)
		a.State.Problems[key] = p
	}
}

func folderOf(problem string) (path string, ok bool) {
	for _, prefix := range []string{engine.FolderProblem, filesProblem, staleProblem} {
		if path, ok = strings.CutPrefix(problem, prefix); ok {
			return path, true
		}
	}
	return "", false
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

// dueProblems returns the notices about what the engine has reported.
func (a *Alerter) dueProblems(now time.Time) []notice {
	var due []notice
	for key, p := range a.State.Problems {
		if strings.HasPrefix(key, filesProblem) || strings.HasPrefix(key, staleProblem) {
			continue
		}
		if !p.Solved.IsZero() {
			kind := p.Kind
			if len(p.Mailed) > 0 { // the one that the user knows about
				kind = p.Mailed[len(p.Mailed)-1]
			}
			title := explain(key, kind).title
			due = append(due, a.solvedNotice(key, title, p.Since, p.Solved, now))
			continue
		}
		e := explain(key, p.Kind)
		last := a.lastSuccess(key, now)
		switch {
		case e.atOnce && !slices.Contains(p.Mailed, p.Kind):
		case !e.atOnce && !stopsBackups(key) && p.MailedAt.IsZero() && a.tooLong(p.Since, last, now):
		default:
			continue
		}
		n := notice{problem: key, order: orderOther, title: e.title}
		if p.Kind == damagedName {
			n.order = orderDamage
		} else if e.atOnce {
			n.order = orderAtOnce
		}
		success := "none yet"
		if !last.IsZero() {
			success = date(last, now)
		}
		n.text = fmt.Sprintf("%s.\n\nWhat happened: %s\n\nSince: %s\nLast successful backup: %s\n\nWhat to do: %s\n\nTechnical message:\n%s\n",
			sentence(e.title), e.happened, date(p.Since, now), success, e.todo, indent(p.Text))
		p.MailedAt = now
		p.Mailed = append(slices.Clone(p.Mailed), p.Kind)
		n.sent = func() { a.store(key, p) }
		due = append(due, n)
	}
	return due
}

// stopsBackups tells whether a problem is a reason for having no backup, so that
// the mail about stale folders tells about it.
func stopsBackups(problem string) bool {
	_, folder := folderOf(problem)
	return folder || problem == engine.TargetProblem || problem == engine.LocalDiskProblem
}

// tooLong tells whether there has been no success for as long as the user accepts.
// Backups can go on while the cleanup or the trial fails. Their success says
// nothing about that problem, so it never counts from later than its start.
func (a *Alerter) tooLong(since, lastSuccess, now time.Time) bool {
	if !lastSuccess.IsZero() {
		since = earliest(since, lastSuccess)
	}
	return now.Sub(since) >= a.Cfg.NoSuccessFor
}

// lastSuccess returns when the folder of a problem was last backed up, or any
// folder if the problem is not about one. It is zero if that never happened.
func (a *Alerter) lastSuccess(problem string, now time.Time) time.Time {
	path, one := folderOf(problem)
	var last time.Time
	for _, f := range a.Folders {
		if at := a.State.Folders[f.Path].LastSuccess; (!one || f.Path == path) && at.After(last) {
			last = at
		}
	}
	return earliest(last, now)
}

// dueFiles returns the notices about files that could not be read for days, one
// for each folder.
func (a *Alerter) dueFiles(now time.Time) []notice {
	var due []notice
	for _, f := range a.Folders {
		key := filesProblem + f.Path
		title := "some files in the folder " + quote(f.Path) + " cannot be read"
		p, mailed := a.State.Problems[key]

		failing := a.State.Folders[f.Path].FailingFiles
		since := now
		var old, added []string // in the last mail or not
		for _, path := range slices.Sorted(maps.Keys(failing)) {
			switch {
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
			due = append(due, a.solvedNotice(key, title, p.Since, now, now))
			continue
		case len(added) == 0, mailed && now.Sub(p.MailedAt) < filesEvery:
			continue
		}

		paths := append(added, old...)
		var list strings.Builder
		for _, path := range paths[:min(len(paths), filesListed)] {
			list.WriteString("  " + clean(path) + "\n")
		}
		if more := len(paths) - filesListed; more > 0 {
			fmt.Fprintf(&list, "  and %d more\n", more)
		}
		due = append(due, notice{
			problem: key, order: orderOther, title: title,
			text: fmt.Sprintf("%s.\n\nWhat happened: These files have failed for at least 3 days, so the backups do not have their newest content. The rest of the folder is backed up.\n\n"+
				"Since: %s\n\nWhat to do: Close the programs that use the files, and check that Rootcellar is allowed to read them. If you do not need them in the backup, exclude them in the configuration.\n\nFiles:\n%s",
				sentence(title), date(since, now), &list),
			sent: func() {
				a.store(key, state.Problem{Since: since, MailedAt: now, Kind: filesName, Mailed: paths})
			},
		})
	}
	return due
}

func (a *Alerter) solvedNotice(problem, title string, since, solved, now time.Time) notice {
	return notice{
		problem: problem, order: orderSolved, title: "solved: " + title,
		text: fmt.Sprintf("Solved: %s.\n\nIt began on %s and was solved by %s. You do not need to do anything.\n",
			title, date(since, now), date(solved, now)),
		sent: func() { delete(a.State.Problems, problem) },
	}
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

// sentence returns s with a capital first letter.
func sentence(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}

// quote does not escape anything, as that would make Windows paths hard to read.
func quote(name string) string { return `"` + clean(name) + `"` }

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

// indent sets a message apart, so that no line in it looks like one of ours.
func indent(text string) string {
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
