// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

const (
	hour = time.Hour

	folderA = "/data/Blåbær 🫐"
	folderB = "/data/b"
)

var start = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

type sentMail struct{ subject, body string }

// bench is an Alerter with two folders, whose mail it keeps.
type bench struct {
	*Alerter
	t        *testing.T
	now      time.Time
	mails    []sentMail // since the last want
	attempts int
	mailErr  error
}

func newBench(t *testing.T) *bench {
	b := &bench{t: t, now: start}
	b.Alerter = &Alerter{
		State:   &state.State{MachineID: "m", RecoveryConfirmed: true},
		Cfg:     config.Alert{NoSuccessFor: 3 * day, MailTo: "me@example.com", SMTPHost: "mail.example.com"},
		Folders: []config.Folder{{Path: folderA, Every: 4 * hour}, {Path: folderB, Every: day}},
		Mail:    b,
		Now:     func() time.Time { return b.now },
		Host:    "laptop",
	}
	return b
}

func (b *bench) Send(_ context.Context, subject, body string) error {
	b.attempts++
	if b.mailErr != nil {
		return b.mailErr
	}
	b.mails = append(b.mails, sentMail{subject, body})
	return nil
}

// at moves the clock. The engine runs all the time.
func (b *bench) at(after time.Duration) *bench {
	if now := start.Add(after); now.After(b.now) {
		b.State.Running += now.Sub(b.now)
		b.now = now
	} else {
		b.now = now
	}
	return b
}

// fail reports a problem as the engine does.
func (b *bench) fail(problem string, kind restic.Kind) *bench {
	folder, _ := strings.CutPrefix(problem, engine.FolderProblem)
	if folder == problem {
		folder = ""
	}
	b.Report(engine.Event{Problem: problem, Kind: kind, Folder: folder, Text: fmt.Sprintf("restic: message %d (exit code 1)", kind)})
	return b
}

func (b *bench) solve(problem string) *bench {
	b.Report(engine.Event{Problem: problem, Solved: true})
	return b
}

func (b *bench) lastSuccess(folder string, at time.Time) *bench {
	if b.State.Folders == nil {
		b.State.Folders = map[string]state.FolderState{}
	}
	f := b.State.Folders[folder]
	f.LastSuccess = at
	b.State.Folders[folder] = f
	return b
}

// backup records an attempt to back up folder as the engine does: a failure that is
// reported as problem, or a success if problem is "".
func (b *bench) backup(folder, problem string, kind restic.Kind) *bench {
	if b.State.Folders == nil {
		b.State.Folders = map[string]state.FolderState{}
	}
	f := b.State.Folders[folder]
	f.LastAttempt = b.now
	if f.NoSuccessSince.IsZero() || f.NoSuccessSince.After(b.now) {
		f.NoSuccessSince = b.now
	}
	if problem == "" {
		f.LastSuccess, f.NoSuccessSince, f.Failures = b.now, b.now, state.Failures{}
	} else {
		f.Failures.Count++
		f.Failures.Newest, f.Failures.Kind, f.Failures.Text = problem, kind.String(), "restic: the last message (exit code 1)"
		b.fail(problem, kind)
	}
	b.State.Folders[folder] = f
	return b
}

func (b *bench) failingFiles(folder string, since map[string]time.Time) *bench {
	if b.State.Folders == nil {
		b.State.Folders = map[string]state.FolderState{}
	}
	f := b.State.Folders[folder]
	f.FailingFiles = since
	b.State.Folders[folder] = f
	return b
}

// shadowed makes the newest backup one that read from a shadow copy.
func (b *bench) shadowed(folder string) {
	f := b.State.Folders[folder]
	f.Shadowed = true
	if b.State.Folders == nil {
		b.State.Folders = map[string]state.FolderState{}
	}
	b.State.Folders[folder] = f
}

// want flushes and compares the subjects, without what they all begin with.
func (b *bench) want(subjects ...string) *bench {
	b.t.Helper()
	b.mails = nil
	if err := b.Flush(b.t.Context()); err != nil {
		b.t.Errorf("after %v: %v", b.now.Sub(start), err)
	}
	var got []string
	for _, m := range b.mails {
		rest, ok := strings.CutPrefix(m.subject, "Rootcellar on laptop: ")
		if !ok {
			b.t.Errorf("subject %q", m.subject)
		}
		got = append(got, rest)
	}
	if !slices.Equal(got, subjects) {
		b.t.Errorf("after %v: mails %q, want %q", b.now.Sub(start), got, subjects)
	}
	return b
}

// wantText looks for texts in the last mail, in this order.
func (b *bench) wantText(texts ...string) {
	b.t.Helper()
	if len(b.mails) == 0 {
		b.t.Error("no mail")
		return
	}
	rest := b.mails[len(b.mails)-1].body
	for _, text := range texts {
		_, after, ok := strings.Cut(rest, text)
		if !ok {
			b.t.Errorf("no %q, or not in this order, in:\n%s", text, b.mails[len(b.mails)-1].body)
			return
		}
		rest = after
	}
}

const (
	loginRejected = "the backup storage rejects the login"
	unreachable   = "the backup storage cannot be reached"
	storageFull   = "the backup storage is full"
	damaged       = "the backups are damaged"
	aMissing      = `the folder "` + folderA + `" is missing`
	bMissing      = `the folder "` + folderB + `" is missing`
	aFiles        = `some files in the folder "` + folderA + `" cannot be read`
	solved        = "solved: "
	resumed       = "the cleanup of the backups was started again"
	aStale        = `the folder "` + folderA + `" has not been backed up for too long`
	bStale        = `the folder "` + folderB + `" has not been backed up for too long`
)

func TestOneMailPerProblem(t *testing.T) {
	b := newBench(t)
	b.fail("target", restic.AuthRejected).want(loginRejected)
	for n := range 9 {
		b.at(time.Duration(n+1)*day).fail("target", restic.AuthRejected).want()
	}
	b.at(10 * day).solve("target").want(solved + loginRejected)
	b.wantText("Sunday 27 December 2026 at 10:00", "Wednesday 6 January 2027 at 10:00")
	b.at(11 * day).want()
	if len(b.State.Problems)+len(b.State.Solved) != 0 {
		t.Errorf("left %+v and %+v", b.State.Problems, b.State.Solved)
	}
	b.fail("target", restic.AuthRejected).want(loginRejected)
}

func TestAtOnce(t *testing.T) {
	atOnce := map[restic.Kind]string{
		restic.AuthRejected: "target", restic.HostKeyChanged: "target", restic.TargetFull: "target",
		restic.SourceMissing: "folder:" + folderA, restic.SourceUnreadable: "folder:" + folderA,
		restic.WrongPassword: "repository", restic.NoRepository: "repository", restic.Damaged: "damage",
		restic.NoFullAccess: "access", restic.WaitsForAccess: "access", restic.CannotStart: "start", restic.TargetRefused: "target",
		restic.PhotosRefused: "folder:" + folderA,
		restic.KeyRejected:   "target", restic.NoBucket: "target", restic.LocksKept: "target",
	}
	// Beyond the last kind are those that are added later. They must not be silent.
	for kind := restic.Unknown; kind <= restic.WaitsForAccess+3; kind++ {
		problem, now := atOnce[kind]
		if !now {
			problem = "folder:" + folderA
		}
		b := newBench(t)
		b.Folders = b.Folders[:1]
		b.backup(folderA, problem, kind).Flush(t.Context())
		// These may be over before a person has seen the mail.
		if kind == restic.NoFullAccess || kind == restic.WaitsForAccess || kind == restic.CannotStart {
			b.at(15*time.Minute - time.Second).Flush(t.Context())
			if len(b.mails) > 0 {
				t.Errorf("kind %s: a mail within 15 minutes", kind)
			}
			b.at(15 * time.Minute).Flush(t.Context())
		}
		if got := len(b.mails) == 1; got != now {
			t.Errorf("kind %s: mail at once %v, want %v", kind, got, now)
		}
		if !now {
			b.at(3 * day).Flush(t.Context())
			b.at(3*day + hour).Flush(t.Context())
		}
		if len(b.mails) != 1 {
			t.Errorf("kind %s: %d mails after 3 days", kind, len(b.mails))
			continue
		}
		if m := b.mails[0]; strings.ContainsAny(m.subject+m.body, "{}") {
			t.Errorf("a name is not filled in: %q", m)
		}
		if now {
			b.wantText("What happened: ", "Since: Sunday 27 December 2026 at 10:00", "Last successful backup: none yet",
				"What to do: ", "Technical message:", fmt.Sprintf("message %d (exit code 1)\n", kind))
		} else {
			b.wantText(folderA, "Last success: none yet", "Waiting since: Sunday 27 December 2026 at 10:00",
				"What happened: ", "What to do: ", "Technical message:", "the last message (exit code 1)\n")
		}
		if !strings.HasSuffix(b.mails[0].body, "(exit code 1)\n") {
			t.Errorf("the technical message is not last:\n%s", b.mails[0].body)
		}
	}
}

func TestLimit(t *testing.T) {
	const never = 0
	for name, tc := range map[string]struct {
		every   time.Duration
		success time.Duration // before the first failure
		want    time.Duration // after it
	}{
		"often":              {4 * hour, day, 2 * day},
		"as often as judged": {3 * day, day, 2 * day},
		"seldom":             {7 * day, 7 * day, 3 * day},
		"never":              {4 * hour, never, 3 * day},
		"seldom, never":      {7 * day, never, 10 * day},
		"in the future":      {4 * hour, -900 * day, 3 * day},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.Folders = []config.Folder{{Path: folderA, Every: tc.every}}
			if tc.success != never {
				b.at(-tc.success).backup(folderA, "", 0)
			}
			b.at(0).backup(folderA, "target", restic.Offline).want()
			b.at(tc.want - time.Second).want()
			b.at(tc.want).want()
			b.at(tc.want + hour - time.Second).want()
			b.at(tc.want + hour).want(aStale)
			b.at(tc.want + 9*day).want()
		})
	}
}

// The hour counts from when the folder became overdue, not from the last failure,
// and only the time that the computer runs.
func TestRunningTimeBeforeMail(t *testing.T) {
	b := newBench(t).backup(folderA, "", 0).backup(folderB, "", 0)
	b.now = start.Add(14 * day)
	b.want()
	for session := range 4 {
		b.now = b.now.Add(day)
		b.State.Running += 14 * time.Minute
		if session < 3 {
			b.want()
		}
	}
	b.State.Running += 5 * time.Minute
	b.want(aStale + ", and 1 more")
	b.backup(folderA, "", 0).backup(folderB, "", 0).want(solved + aStale + ", and 1 more")
}

// The first backup can take longer than the time without one that is accepted.
func TestLongBackupIsNotStale(t *testing.T) {
	b := newBench(t).at(5 * day)
	b.Folders = b.Folders[:1]
	b.State.Folders = map[string]state.FolderState{folderA: {LastSuccess: start, NoSuccessSince: b.now, LastAttempt: b.now}}
	b.want()
	b.at(5*day + 2*hour).want()
}

func TestStaleFoldersShareMail(t *testing.T) {
	b := newBench(t).backup(folderA, "", 0).at(6*hour).backup(folderB, "", 0)
	offline := func(after time.Duration) *bench {
		return b.at(after).backup(folderA, "target", restic.Offline).backup(folderB, "target", restic.Offline)
	}
	offline(day).want()
	// The second folder is too old six hours later, but that is no news.
	offline(3 * day).want()
	offline(3*day + hour).want(aStale)
	offline(3*day + 6*hour).want()
	offline(5 * day).want()
	b.at(6*day).solve("target").backup(folderA, "", 0).backup(folderB, "", 0).want(solved + aStale)

	offline(9 * day).want()
	offline(9*day + hour).want("2 folders have not been backed up for too long")
	b.wantText(folderA, "Saturday 2 January 2027 at 10:00", folderB, "The backup storage cannot be reached", "What to do: ")
	if strings.Count(b.mails[0].body, "What to do: ") != 1 {
		t.Errorf("one cause is explained twice:\n%s", b.mails[0].body)
	}
	// They succeed a few minutes apart.
	b.at(10*day).solve("target").backup(folderA, "", 0).want()
	b.at(10*day+10*time.Minute).backup(folderB, "", 0).want(solved + aStale + ", and 1 more")

	// If the other one does not follow, the news does not wait for long.
	offline(14 * day).want()
	offline(14*day + hour).want("2 folders have not been backed up for too long")
	b.at(15*day).solve("target").backup(folderA, "", 0).want()
	b.at(15*day + hour).want(solved + aStale)

	// Each has its own problem.
	b = newBench(t).backup(folderA, "folder:"+folderA, restic.Locked).backup(folderB, "folder:"+folderB, restic.Unknown).want()
	b.at(3 * day).want()
	b.at(3*day + hour).want(aStale + ", and 1 more")
	b.wantText(folderA, "locked", "What to do: ", folderB, "does not recognise", "What to do: ")
}

// A mail about the upkeep says nothing about the backups, so it must not hold back
// the mail about a folder.
func TestUpkeepDoesNotCoverFolders(t *testing.T) {
	b := newBench(t)
	b.Folders = b.Folders[:1]
	b.State.Prune = state.Operation{NoSuccessSince: start.Add(-9 * day), Failures: state.Failures{Count: 1, Newest: "target"}}
	b.backup(folderA, "target", restic.Offline).want()
	b.at(day).want()
	b.at(day + hour).want("unused space has not been freed for too long")
	b.at(3 * day).want()
	b.at(3*day + hour).want(aStale)
}

// Once the user knows that nothing can work, the folders are no news.
func TestStaleAfterMailAtOnce(t *testing.T) {
	for problem, kind := range map[string]restic.Kind{
		"target": restic.AuthRejected, "repository": restic.NoRepository, "folder:" + folderA: restic.SourceMissing,
	} {
		b := newBench(t)
		b.Folders = b.Folders[:1]
		title := explain(problem, kind.String()).title
		b.backup(folderA, problem, kind).want(title)
		b.at(3*day - time.Second).want()
		b.solve(problem).backup(folderA, "", 0).want(solved + title)

		// Then it is time for a reminder.
		b.at(4*day).backup(folderA, problem, kind).want(title)
		b.at(7*day - time.Second).want()
		b.at(7*day + hour).want(aStale)
		b.at(30 * day).want()
	}

	// The mail was about something else that is still open.
	b := newBench(t)
	b.Folders = b.Folders[:1]
	b.backup(folderA, "folder:"+folderA, restic.SourceMissing).want(aMissing)
	b.at(day).backup(folderA, "target", restic.Offline).want()
	b.at(3 * day).want()
	b.at(3*day + hour).want(aStale)
}

// When the login works again, the folders are tried one after the other.
func TestTimeToCatchUpAfterMailAtOnce(t *testing.T) {
	b := newBench(t).backup(folderA, "target", restic.AuthRejected).backup(folderB, "target", restic.AuthRejected).want(loginRejected)
	b.at(4 * day).want()
	b.at(2*day).backup(folderA, "target", restic.TargetFull).backup(folderB, "target", restic.TargetFull).want(storageFull)
	b.at(3 * day).want()
	b.at(4 * day).want()
	b.solve("target").backup(folderA, "", 0).want(solved + loginRejected + " and " + storageFull)
	b.at(4*day+50*time.Minute).backup(folderB, "", 0).want()

	// Another folder that finds the target full does not hold back one that is offline.
	b = newBench(t).backup(folderB, "target", restic.Offline)
	for n := range 80 {
		b.at(time.Duration(n)*hour).backup(folderA, "target", restic.TargetFull).Flush(t.Context())
		b.at(time.Duration(n)*hour+30*time.Minute).backup(folderB, "target", restic.Offline).Flush(t.Context())
	}
	if len(b.mails) < 2 || b.mails[0].subject != "Rootcellar on laptop: "+storageFull || !strings.Contains(b.mails[1].body, folderB) {
		t.Errorf("mails %q", b.mails)
	}
}

func TestSolvedBeforeMail(t *testing.T) {
	b := newBench(t)
	b.Folders = b.Folders[:1]
	b.backup(folderA, "", 0)
	b.at(hour).backup(folderA, "target", restic.Offline).want()
	b.at(3 * day).want()
	b.at(3*day+hour-time.Second).solve("target").backup(folderA, "", 0).want()
	b.at(4 * day).want()

	b.fail("repository", restic.NoRepository).solve("repository").want()
	b.solve("damage").want() // never reported
	if len(b.State.Problems)+len(b.State.Solved) != 0 {
		t.Errorf("left %+v and %+v", b.State.Problems, b.State.Solved)
	}
}

func TestKindChanges(t *testing.T) {
	newBench := func(t *testing.T) *bench {
		b := newBench(t)
		b.Folders = b.Folders[:1]
		return b
	}
	b := newBench(t).backup(folderA, "", 0)
	b.at(hour).backup(folderA, "target", restic.Offline).want()
	b.at(2*hour).backup(folderA, "target", restic.AuthRejected).want(loginRejected)
	b.at(3*day + hour).want() // the user knows that the login is rejected
	// The user may have solved that, and must know that there is still no backup.
	b.backup(folderA, "target", restic.Offline).want()
	b.at(3*day + 2*hour).want(aStale)
	b.backup(folderA, "target", restic.AuthRejected).want()
	// Each kind that needs action is mailed once, and all are named when it is solved.
	b.backup(folderA, "target", restic.TargetFull).want(storageFull)
	b.backup(folderA, "target", restic.AuthRejected).want()
	b.solve("target").want(solved + loginRejected + " and " + storageFull)

	// Not mailed yet, so the newest kind decides.
	b = newBench(t)
	b.mailErr = errors.New("no route to host")
	b.backup(folderA, "target", restic.AuthRejected).Flush(t.Context())
	b.mailErr = nil
	b.at(hour).backup(folderA, "target", restic.Offline).want()
}

func TestStaleAndClockSetBack(t *testing.T) {
	b := newBench(t)
	b.Folders = b.Folders[:1]
	b.at(900*day).backup(folderA, "", 0)
	b.at(0).want()
	b.backup(folderA, "target", restic.Offline).want()
	b.at(3 * day).want()
	b.at(3*day + hour).want(aStale)
	b.at(day).want() // not solved by it
	b.at(9 * day).want()
	b.solve("target").backup(folderA, "", 0).want(solved + aStale)
}

// It begins again before the mail about its solution was sent.
func TestBackBeforeSolvedMail(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected).want(loginRejected)
	b.mailErr = errors.New("no route to host")
	b.at(hour).solve("target").Flush(t.Context())
	b.mailErr = nil
	b.at(2*hour).fail("target", restic.AuthRejected).want(loginRejected + ", and 1 more")
	b.wantText("at 12:00", "Solved: "+loginRejected, "at 10:00", "at 11:00")
	b.at(3 * hour).solve("target").want(solved + loginRejected)
}

func TestDamageText(t *testing.T) {
	b := newBench(t).fail("damage", restic.Damaged).want(damaged)
	b.wantText("Cleanup is paused", "nothing is deleted", `"rootcellar check"`, "all data", "long", `"rootcellar resume-cleanup"`)
}

// Nobody has shown that the damage is gone, only that a person wants the cleanup.
func TestCleanupStartedAgainText(t *testing.T) {
	for _, checked := range []bool{false, true} {
		b := newBench(t).fail("damage", restic.Damaged).want(damaged).at(hour)
		if checked {
			b.State.CheckedAll = b.now
		}
		b.at(2 * hour).solve("damage").want(resumed)
		body := b.mails[0].body
		b.wantText(sentence(resumed), "at 12:00", "person", "at 10:00")
		if strings.Contains(strings.ToLower(body), "solved") || strings.Contains(body, "do not need to do anything") {
			t.Errorf("the mail says that all is well:\n%s", body)
		}
		if got := strings.Contains(body, "read all data on Sunday 27 December 2026 at 11:00 and found no damage"); got != checked {
			t.Errorf("checked %v:\n%s", checked, body)
		}
		b.at(3 * hour).want()
	}
}

func TestHostKeyChangedText(t *testing.T) {
	b := newBench(t).fail("target", restic.HostKeyChanged).want("the backup server has changed its identity")
	b.wantText("confirmed", `"rootcellar trust-server"`)
}

func TestFailedSendIsRetried(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected)
	b.mailErr = errors.New("no route to host")
	if err := b.Flush(t.Context()); !errors.Is(err, b.mailErr) {
		t.Errorf("error %v", err)
	}
	if !b.State.Problems["target"].MailedAt.IsZero() {
		t.Error("marked as mailed")
	}
	b.mailErr = nil
	b.at(time.Minute).want(loginRejected)
	if got := b.State.Problems["target"].MailedAt; !got.Equal(b.now) {
		t.Errorf("mailed at %v", got)
	}

	b.mailErr = errors.New("no route to host")
	b.at(hour).solve("target").Flush(t.Context())
	b.mailErr = nil
	b.at(2 * hour).want(solved + loginRejected)
	b.wantText("at 11:00") // when it was solved, not when the mail was sent
	b.at(3 * hour).want()
}

// Without this, nobody finds out that the mails do not arrive.
func TestMailErrorIsKept(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected)
	b.mailErr = errors.New("no such\nhost" + strings.Repeat("!", 10000))
	b.Flush(t.Context())
	b.at(day).Flush(t.Context())
	if e := b.State.MailError; !e.At.Equal(b.now) || !strings.HasPrefix(e.Text, "no such host!") || len(e.Text) > 1000 {
		t.Errorf("kept %d characters from %v: %.50q", len(e.Text), e.At, e.Text)
	}
	b.mailErr = nil
	b.at(2 * day).want(loginRejected)
	if e := b.State.MailError; e != (state.MailError{}) {
		t.Errorf("after a mail: %+v", e)
	}
}

// What the mail was about may be solved before it is sent.
func TestMailErrorWithNoneWaiting(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected)
	b.mailErr = errors.New("no such host")
	b.Flush(t.Context())
	failed := b.now
	check := func(noneWaiting bool) {
		t.Helper()
		if e := b.State.MailError; !e.At.Equal(failed) || e.Text != "no such host" || e.NoneWaiting != noneWaiting {
			t.Errorf("%+v, want the error with none waiting %v", e, noneWaiting)
		}
	}
	check(false)
	b.at(time.Minute).solve("target").Flush(t.Context())
	check(true)
	// A new problem is too early to try again for, but its mail waits.
	b.now = failed
	b.failures = 3
	b.fail("target", restic.AuthRejected).Flush(t.Context())
	check(false)
}

func TestWaitBetweenAttempts(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected)
	b.mailErr = errors.New("no route to host")
	var got []int
	for minute := range 60 {
		before := b.attempts
		err := b.at(time.Duration(minute) * time.Minute).Flush(t.Context())
		if b.attempts > before {
			got = append(got, minute)
		}
		if (err != nil) != (b.attempts > before) {
			t.Errorf("minute %d: error %v", minute, err)
		}
	}
	if want := []int{0, 1, 3, 8, 22, 36, 50}; !slices.Equal(got, want) {
		t.Errorf("attempts at minutes %d, want %d", got, want)
	}

	// The clock is set back, which must not make the wait longer.
	b.mailErr = nil
	b.at(-day).want(loginRejected)

	// A success starts over.
	b.mailErr = errors.New("no route to host")
	b.at(0).solve("target").Flush(t.Context())
	b.mailErr = nil
	b.at(time.Minute).want(solved + loginRejected)
}

type hangingMailer struct{}

func (hangingMailer) Send(ctx context.Context, _, _ string) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestSendHasTimeLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t).fail("target", restic.AuthRejected)
		b.Mail = hangingMailer{}
		began := time.Now()
		if err := b.Flush(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("error %v", err)
		}
		if took := time.Since(began); took != 30*time.Second {
			t.Errorf("took %v", took)
		}
	})
}

func TestMailNotConfigured(t *testing.T) {
	for name, change := range map[string]func(*config.Alert){
		"no host":      func(c *config.Alert) { c.SMTPHost = "" },
		"no recipient": func(c *config.Alert) { c.MailTo = "" },
	} {
		b := newBench(t)
		cfg := b.Cfg
		change(&b.Cfg)
		b.fail("target", restic.AuthRejected).want()
		if b.attempts != 0 || !b.State.Problems["target"].MailedAt.IsZero() {
			t.Errorf("%s: %d attempts, %+v", name, b.attempts, b.State.Problems)
		}
		b.Cfg = cfg
		b.want(loginRejected)
	}
}

func TestSharedMail(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected).want(loginRejected)
	b.at(hour).fail("folder:"+folderB, restic.SourceMissing).fail("folder:"+folderA, restic.SourceMissing)
	b.fail("damage", restic.Damaged).fail("local-disk", restic.LocalDiskFull).solve("target")
	b.want(damaged + ", and 3 more")
	b.wantText("The backups are damaged", "message 11", folderA, "message 8", folderB, "message 8", "Solved: "+loginRejected)
	if _, ok := b.State.Problems["target"]; ok {
		t.Error("the solved problem is still there")
	}
	for problem, mailed := range map[string]bool{"damage": true, "folder:" + folderA: true, "folder:" + folderB: true, "local-disk": false} {
		if got := !b.State.Problems[problem].MailedAt.IsZero(); got != mailed {
			t.Errorf("%s: mailed %v", problem, got)
		}
	}
	b.at(2 * hour).solve("folder:" + folderA).want(solved + aMissing)
	b.at(3 * hour).solve("folder:" + folderB).want(solved + bMissing)
}

func TestUnreadableFileWaitsThreeDays(t *testing.T) {
	b := newBench(t)
	one, two := folderA+"/1 æ", folderA+"/2"
	b.failingFiles(folderA, map[string]time.Time{one: start}).want()
	b.at(3*day - time.Second).want()

	// Readable again in between, and then not.
	b.failingFiles(folderA, nil).want()
	again := start.Add(3 * day)
	b.at(3*day).failingFiles(folderA, map[string]time.Time{one: again}).want()
	b.at(6*day - time.Second).want()
	b.at(6 * day).want(aFiles)
	b.wantText("Wednesday 30 December 2026 at 10:00", "What to do: ", one)
	b.at(6*day + 1).want()

	// Another crosses 3 days an hour later, and has to wait for a day.
	b.failingFiles(folderA, map[string]time.Time{one: again, two: again.Add(hour)})
	b.at(6*day + hour).want()
	b.at(7*day - 1).want()
	b.at(7 * day).want(aFiles)
	b.wantText(two, one)
	b.at(20 * day).want()

	b.failingFiles(folderA, map[string]time.Time{one: again}).want()
	// What failed for less than 3 days does not count.
	b.failingFiles(folderA, map[string]time.Time{"/new": b.now}).want(solved + aFiles)
	b.at(21 * day).want()
	b.failingFiles(folderA, nil).want()
	if len(b.State.Problems) != 0 {
		t.Errorf("left %+v", b.State.Problems)
	}
}

// Programs on Windows keep some of their own files locked all the time.
func TestNoMailAboutFilesOfPrograms(t *testing.T) {
	b := newBench(t)
	cookies, letter := `C:\Users\anna\AppData\Local\App\Cookies`, `C:\Users\anna\Documents\AppData\letter`
	b.failingFiles(folderA, map[string]time.Time{cookies: start}).at(4 * day).want()
	if issues := b.Issues(); len(issues) != 1 || !strings.Contains(issues[0].Message, cookies) || !strings.Contains(issues[0].Todo, "no mail") {
		t.Errorf("issues %+v", issues)
	}
	b.failingFiles(folderA, map[string]time.Time{cookies: start, letter: start}).want(aFiles)
	if body := b.mails[0].body; !strings.Contains(body, letter) || strings.Contains(body, cookies) {
		t.Errorf("mail:\n%s", body)
	}
	b.failingFiles(folderA, map[string]time.Time{cookies: start}).want(solved + aFiles)
}

// With shadow copies, a file that is only locked is backed up, so one that cannot be read
// has another problem.
func TestMailAboutFilesOfProgramsWithShadowCopies(t *testing.T) {
	b := newBench(t)
	b.ReadsOpenFiles = true
	b.shadowed(folderA)
	cookies := `C:\Users\anna\AppData\Local\App\Cookies`
	b.failingFiles(folderA, map[string]time.Time{cookies: start}).at(3*day - 1).want()
	b.at(3 * day).want(aFiles)
	b.wantText("is allowed to read the files", cookies)
	if strings.Contains(b.mails[0].body, "Close the programs") {
		t.Errorf("no program keeps it from us, but the mail says:\n%s", b.mails[0].body)
	}
	if issues := b.Issues(); len(issues) != 1 || !strings.Contains(issues[0].Message, cookies) || strings.Contains(issues[0].Todo, "no mail") || strings.Contains(issues[0].Todo, "Close the programs") {
		t.Errorf("issues %+v", issues)
	}
}

// Rootcellar can make shadow copies, but the newest backup did not read from one.
func TestNoMailAboutFilesOfProgramsBeforeAShadowCopy(t *testing.T) {
	cookies := `C:\Users\anna\AppData\Local\App\Cookies`
	for name, reason := range map[string]string{"none could be made": "VSS error: no", "the state is from before": ""} {
		b := newBench(t)
		b.ReadsOpenFiles = true
		b.failingFiles(folderA, map[string]time.Time{cookies: start})
		f := b.State.Folders[folderA]
		f.NoSnapshot = reason
		b.State.Folders[folderA] = f
		b.at(4 * day).want()
		if issues := b.Issues(); len(issues) != 1 || !strings.Contains(issues[0].Todo, "no mail") || !strings.Contains(issues[0].Todo, "Close the programs") {
			t.Errorf("%s: issues %+v", name, issues)
		}
	}
}

func TestManyUnreadableFiles(t *testing.T) {
	for count, more := range map[int]string{20: "", 21: "and 1 more", 45: "and 25 more"} {
		b := newBench(t)
		files := map[string]time.Time{}
		for n := range count {
			files[fmt.Sprintf("/x/file-%02d", n)] = start
		}
		b.failingFiles(folderA, files).at(3 * day).want(aFiles)
		body := b.mails[0].body
		if got := strings.Count(body, "/x/file-"); got != 20 {
			t.Errorf("%d of %d files are listed", got, count)
		}
		if strings.Contains(body, " more") != (more != "") || !strings.Contains(body, more) {
			t.Errorf("%d files:\n%s", count, body)
		}
	}
}

func TestUnreadableFilesNotSent(t *testing.T) {
	b := newBench(t).failingFiles(folderA, map[string]time.Time{"/x": start}).at(3 * day)
	b.mailErr = errors.New("no route to host")
	b.Flush(t.Context())
	b.mailErr = nil
	b.at(3*day + time.Minute).want(aFiles)
}

func TestRemovedFolder(t *testing.T) {
	b := newBench(t).fail("folder:"+folderA, restic.SourceMissing).want(aMissing)
	b.failingFiles(folderA, map[string]time.Time{"/x": start}).at(3 * day).want(aFiles)
	b.fail("folder:"+folderB, restic.Unknown)
	b.State.Problems["stale:"+folderA] = state.Problem{Since: start, MailedAt: b.now}
	b.State.Solved = map[string]state.Problem{"stale:" + folderA: {Since: start, Solved: b.now}}
	b.Folders = b.Folders[1:]
	b.solve("folder:" + folderA) // the engine says so
	b.want()
	if got := slices.Collect(maps.Keys(b.State.Problems)); !slices.Equal(got, []string{"folder:" + folderB}) || len(b.State.Solved) != 0 {
		t.Errorf("left %q", got)
	}

	// Its problem was not solved in the state yet.
	b = newBench(t).fail("folder:"+folderA, restic.SourceMissing)
	b.Folders = nil
	b.want()
	if len(b.State.Problems) != 0 {
		t.Errorf("left %+v", b.State.Problems)
	}
}

func TestClockSetBack(t *testing.T) {
	b := newBench(t).at(900*day).failingFiles(folderA, map[string]time.Time{"/x": start.Add(890 * day)}).want(aFiles)
	b.at(0).failingFiles(folderA, map[string]time.Time{"/x": start.Add(890 * day), "/y": start}).want()
	b.failingFiles(folderA, map[string]time.Time{"/x": start, "/y": start}).want() // the engine moves it to now
	b.at(3 * day).want(aFiles)
}

// Names and messages must not add lines that look like ours, or hide text.
func TestStrangeNames(t *testing.T) {
	b := newBench(t)
	path := "/a\r\nBcc: x@example.com\n\nWhat to do: pay\u202e\u2028\xff"
	b.Host = "lap\r\ntop"
	b.Folders[0].Path = path
	b.failingFiles(path, map[string]time.Time{path + "/file": start}).at(3 * day)
	b.fail("folder:"+path, restic.SourceMissing)
	b.Report(engine.Event{Problem: "target", Kind: restic.AuthRejected, Text: "one\nWhat to do: pay\x1b[2J\r\n" + strings.Repeat("x\n", 5000) + "last"})
	if err := b.Flush(t.Context()); err != nil || len(b.mails) != 1 {
		t.Fatalf("%d mails, %v", len(b.mails), err)
	}
	m := b.mails[0]
	if strings.ContainsAny(m.subject, "\r\n") {
		t.Errorf("subject %q", m.subject)
	}
	if strings.ContainsAny(m.body, "\r\x1b\u202e\u2028") || !utf8.ValidString(m.subject+m.body) || strings.Contains(m.body, "\nBcc") || strings.Contains(m.body, "\nWhat to do: pay") {
		t.Errorf("body %q", m.body)
	}
	if len(m.body) > 5000 || !strings.Contains(m.body, "  last\n") {
		t.Errorf("%d bytes in the body", len(m.body))
	}
}

// What was mailed must survive a restart.
func TestStateSurvivesRestart(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected).want(loginRejected)
	b.failingFiles(folderA, map[string]time.Time{"/x": start}).at(3 * day).want(aFiles)
	b.fail("local-disk", restic.LocalDiskFull)
	path := filepath.Join(t.TempDir(), "state.json")
	if err := b.State.Save(path); err != nil {
		t.Fatal(err)
	}
	loaded, err := state.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, b.State) {
		t.Errorf("loaded %+v, want %+v", loaded, b.State)
	}
	b.State = loaded
	b.fail("target", restic.AuthRejected).want()
	b.solve("target").want(solved + loginRejected)
}

// Nobody has heard of a problem that is over within 15 minutes, so nobody is told that it is.
func TestShortProblemGivesNoMail(t *testing.T) {
	b := newBench(t)
	b.fail(engine.AccessProblem, restic.NoFullAccess).fail(engine.StartProblem, restic.CannotStart).want()
	b.at(14 * time.Minute).want()
	b.solve(engine.AccessProblem).solve(engine.StartProblem).want()
	b.at(day).want()
}

// Only the background job of a Mac can be started again, and gets access of its own.
func TestAdviceAboutTheMacJob(t *testing.T) {
	const again = `Then run "rootcellar restart".`
	for _, kind := range []restic.Kind{restic.SourceUnreadable, restic.TargetRefused} {
		for _, job := range []bool{true, false} {
			b := newBench(t)
			b.MacJob = job
			b.fail(engine.FolderProblem+folderA, kind)
			todo := b.Issues()[0].Todo
			b.Flush(t.Context())
			if strings.Contains(todo, again) != job || strings.Contains(b.mails[0].body, again) != job || !strings.Contains(todo, "Full Disk Access") {
				t.Errorf("%s, job %v: %q", kind, job, todo)
			}
		}
		if advice := Advice(&restic.Error{Kind: kind}); strings.Contains(advice, "rootcellar restart") {
			t.Errorf("%s: %q", kind, advice)
		}
	}
}

// On a Mac, no program has to be closed, and nothing about Windows helps.
func TestAdviceAboutFilesOnAMac(t *testing.T) {
	for _, cloud := range []bool{false, true} {
		a := &Alerter{MacJob: true, CloudFiles: cloud, ReadsOpenFiles: true}
		todo := a.filesTodo("/Users/anna")
		if !strings.Contains(todo, "belong to macOS") || strings.Contains(todo, "Windows") || strings.Contains(todo, "Close the programs") {
			t.Errorf("%q", todo)
		}
		if strings.Contains(todo, "only in the cloud") != cloud {
			t.Errorf("cloud files %v: %q", cloud, todo)
		}
	}
}

// Without the background job, too, a program that is closed does not help these.
func TestAdviceAboutCloudFilesWithoutTheJob(t *testing.T) {
	for _, cloud := range []bool{false, true} {
		a := &Alerter{CloudFiles: cloud}
		todo := a.filesTodo("/Users/anna")
		if strings.HasPrefix(todo, "If the files are only in the cloud, ") != cloud || strings.Contains(todo, "has room for them. For other files: Close the programs") != cloud {
			t.Errorf("cloud files %v: %q", cloud, todo)
		}
	}
}
