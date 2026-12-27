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

func (b *bench) at(after time.Duration) *bench {
	b.now = start.Add(after)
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
		f.Failures.Newest, f.Failures.Text = problem, "restic: the last message (exit code 1)"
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
	if len(b.State.Problems) != 0 {
		t.Errorf("left %+v", b.State.Problems)
	}
	b.fail("target", restic.AuthRejected).want(loginRejected)
}

func TestAtOnce(t *testing.T) {
	atOnce := []restic.Kind{restic.AuthRejected, restic.HostKeyChanged, restic.TargetFull, restic.SourceMissing,
		restic.SourceUnreadable, restic.WrongPassword, restic.NoRepository, restic.Damaged}
	// Beyond the last kind are those that are added later. They must not be silent.
	for kind := restic.Unknown; kind <= restic.LocalDiskFull+3; kind++ {
		for _, problem := range []string{"target", "repository", "trial", "local-disk", "folder:" + folderA} {
			b := newBench(t).fail(problem, kind)
			b.Flush(t.Context())
			if got, want := len(b.mails) == 1, slices.Contains(atOnce, kind); got != want {
				t.Errorf("%s with kind %d: mail at once %v, want %v", problem, kind, got, want)
			}
			b.at(3 * day).Flush(t.Context())
			// Those about backups are left to the mail about the folder.
			want := 0
			if slices.Contains(atOnce, kind) || problem == "repository" || problem == "trial" {
				want = 1
			}
			if len(b.mails) != want {
				t.Errorf("%s with kind %d: %d mails after 3 days, want %d", problem, kind, len(b.mails), want)
			}
			if want == 0 || len(b.mails) == 0 {
				continue
			}
			if m := b.mails[0]; strings.ContainsAny(m.subject+m.body, "{}") {
				t.Errorf("a name is not filled in: %q", m)
			}
			b.wantText("What happened: ", "Since: Sunday 27 December 2026 at 10:00", "Last successful backup: none yet",
				"What to do: ", "Technical message:", fmt.Sprintf("message %d (exit code 1)\n", kind))
			if !strings.HasSuffix(b.mails[0].body, "(exit code 1)\n") {
				t.Errorf("the technical message is not last:\n%s", b.mails[0].body)
			}
		}
	}
}

func TestHostKeyChangedText(t *testing.T) {
	b := newBench(t).fail("target", restic.HostKeyChanged).want("the backup server has changed its identity")
	b.wantText("confirmed", `"rootcellar trust-server"`)
}

func TestStaleFolder(t *testing.T) {
	kinds := map[restic.Kind]string{
		restic.Offline: "target", restic.LocalDiskFull: "local-disk", restic.Locked: "folder:" + folderA,
		restic.Interrupted: "folder:" + folderA, restic.Unknown: "folder:" + folderA, restic.SourceExcluded: "folder:" + folderA,
		restic.LocalDiskFull + 3: "folder:" + folderA,
	}
	for kind, problem := range kinds {
		t.Run(fmt.Sprint(kind), func(t *testing.T) {
			b := newBench(t)
			b.Folders = b.Folders[:1]
			b.backup(folderA, "", 0).want()
			for d := range 3 {
				b.at(time.Duration(d)*day+hour).backup(folderA, problem, kind).want()
			}
			b.at(3*day-time.Second).backup(folderA, problem, kind).want()
			b.at(3*day).backup(folderA, problem, kind).want(aStale)
			b.wantText("The folder", "Last backup: Sunday 27 December 2026 at 10:00", "What happened: ", "What to do: ",
				"Technical message:", "the last message")
			if strings.ContainsAny(b.mails[0].body, "{}") {
				t.Errorf("a name is not filled in: %q", b.mails[0])
			}
			b.at(9*day).backup(folderA, problem, kind).want()
			b.at(10*day).solve(problem).backup(folderA, "", 0).want(solved + aStale)
			b.at(11*day).backup(folderA, problem, kind).want()
		})
	}
}

func TestStaleAfter(t *testing.T) {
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
			b.at(tc.want-time.Second).backup(folderA, "target", restic.Offline).want()
			b.at(tc.want).backup(folderA, "target", restic.Offline).want(aStale)
			if tc.success == never {
				b.wantText("Last backup: none; first tried on Sunday 27 December 2026 at 10:00")
			}
		})
	}
}

// The first backup can take longer than the time without one that is accepted.
func TestLongBackupIsNotStale(t *testing.T) {
	b := newBench(t).at(5 * day)
	b.State.Folders = map[string]state.FolderState{folderA: {LastSuccess: start, NoSuccessSince: b.now, LastAttempt: b.now}}
	b.want()
}

// What other folders do does not hide one that never gets through.
func TestOneFolderNeverSucceeds(t *testing.T) {
	b := newBench(t)
	for d := range 3 {
		b.at(time.Duration(d)*day).backup(folderA, "target", restic.Offline).want()
		b.at(time.Duration(d)*day+hour).solve("target").backup(folderB, "", 0).want()
	}
	b.at(3*day).backup(folderA, "target", restic.Offline)
	b.solve("target").backup(folderB, "", 0) // in the same pass, so there is no open problem
	b.want(aStale)
	b.wantText("A large folder can take", "the last message")
	b.at(4*day).backup(folderA, "", 0).want(solved + aStale)
}

func TestStaleFoldersShareMail(t *testing.T) {
	b := newBench(t).backup(folderA, "", 0).at(6*hour).backup(folderB, "", 0)
	offline := func(after time.Duration) *bench {
		return b.at(after).backup(folderA, "target", restic.Offline).backup(folderB, "target", restic.Offline)
	}
	offline(day).want()
	// The second folder is too old six hours later, but that is no news.
	offline(3 * day).want(aStale)
	offline(3*day + 6*hour).want()
	offline(5 * day).want()
	b.at(6*day).solve("target").backup(folderA, "", 0).backup(folderB, "", 0).want(solved + aStale)

	offline(6*day + hour).want()
	offline(10 * day).want("2 folders have not been backed up for too long")
	b.wantText(folderA, "Saturday 2 January 2027 at 10:00", folderB, "The backup storage cannot be reached", "What to do: ")
	if strings.Count(b.mails[0].body, "What to do: ") != 1 {
		t.Errorf("one cause is explained twice:\n%s", b.mails[0].body)
	}
	// They succeed a few minutes apart.
	b.at(11*day).solve("target").backup(folderA, "", 0).want()
	b.at(11*day+10*time.Minute).backup(folderB, "", 0).want(solved + aStale + ", and 1 more")

	// If the other one does not follow, the news does not wait for long.
	offline(20 * day).want("2 folders have not been backed up for too long")
	b.at(21*day).solve("target").backup(folderA, "", 0).want()
	b.at(21*day + hour).want(solved + aStale)

	// Each has its own problem.
	b = newBench(t).backup(folderA, "folder:"+folderA, restic.Locked).backup(folderB, "folder:"+folderB, restic.Unknown).want()
	b.at(3*day).backup(folderA, "folder:"+folderA, restic.Locked).backup(folderB, "folder:"+folderB, restic.Unknown)
	b.want(aStale + ", and 1 more")
	b.wantText(folderA, "locked", "What to do: ", folderB, "does not recognise", "What to do: ")
}

// Once the user knows that nothing can work, the folders are no news.
func TestStaleAfterMailAtOnce(t *testing.T) {
	for problem, kind := range map[string]restic.Kind{
		"target": restic.AuthRejected, "repository": restic.NoRepository, "folder:" + folderA: restic.SourceMissing,
	} {
		b := newBench(t)
		b.Folders = b.Folders[:1]
		b.backup(folderA, problem, kind).Flush(t.Context())
		if len(b.mails) != 1 {
			t.Fatalf("%s: %d mails", problem, len(b.mails))
		}
		b.at(9*day).backup(folderA, problem, kind).want()
		b.solve(problem).backup(folderA, "", 0)
		b.Flush(t.Context())
		if len(b.mails) != 1 || strings.Contains(b.mails[0].body, "too long") {
			t.Errorf("%s: solved with %q", problem, b.mails)
		}
	}

	// It is mailed at the same time.
	b := newBench(t).backup(folderA, "target", restic.Offline)
	b.at(4*day).backup(folderA, "target", restic.AuthRejected).want(loginRejected)
	if strings.Contains(b.mails[0].body, "too long") {
		t.Errorf("body %q", b.mails[0].body)
	}

	// The mail was about something else that is still open.
	b = newBench(t).backup(folderA, "folder:"+folderA, restic.SourceMissing).want(aMissing)
	b.at(day).backup(folderA, "target", restic.Offline).want()
	b.at(3*day).backup(folderA, "target", restic.Offline).want(aStale)

	// The login works again, and then the folder has another problem.
	b = newBench(t).backup(folderA, "target", restic.AuthRejected).want(loginRejected)
	b.at(3*day).solve("target").backup(folderA, "folder:"+folderA, restic.Locked).want(aStale + ", and 1 more")
}

func TestSolvedBeforeMail(t *testing.T) {
	b := newBench(t).backup(folderA, "", 0)
	b.at(hour).backup(folderA, "target", restic.Offline).want()
	b.at(2*day).solve("target").backup(folderA, "", 0).want()
	b.at(4 * day).want()

	b.fail("repository", restic.NoRepository).solve("repository").want()
	b.solve("trial").want() // never reported
	if len(b.State.Problems) != 0 {
		t.Errorf("left %+v", b.State.Problems)
	}
}

func TestKindChanges(t *testing.T) {
	// Not mailed yet, so the newest kind decides.
	b := newBench(t).backup(folderA, "", 0)
	b.at(hour).backup(folderA, "target", restic.Offline).want()
	b.at(2*hour).backup(folderA, "target", restic.AuthRejected).want(loginRejected)
	b.at(3*hour).backup(folderA, "target", restic.Offline).want()
	b.at(9*day).backup(folderA, "target", restic.Offline).want() // it was mailed, and is still open
	b.fail("target", restic.AuthRejected).want()
	b.solve("target").backup(folderA, "", 0).want(solved + loginRejected)

	b = newBench(t)
	b.mailErr = errors.New("no route to host")
	b.backup(folderA, "target", restic.AuthRejected).Flush(t.Context())
	b.mailErr = nil
	b.at(hour).backup(folderA, "target", restic.Offline).want()
	b.at(3*day).backup(folderA, "target", restic.Offline).want(aStale)

	// Now something needs action.
	b.backup(folderA, "target", restic.AuthRejected).want(loginRejected)
	b.at(4*day).backup(folderA, "target", restic.AuthRejected).want()
	// The user can act on the login and then not know about this.
	b.backup(folderA, "target", restic.TargetFull).want(storageFull)
	b.backup(folderA, "target", restic.AuthRejected).want()
	b.backup(folderA, "target", restic.Offline).want()
	b.at(9 * day).want()
	b.solve("target").want(solved + storageFull)
}

func TestStaleAndClockSetBack(t *testing.T) {
	b := newBench(t).at(900*day).backup(folderA, "", 0)
	b.at(0).want() // nothing was tried yet
	b.backup(folderA, "target", restic.Offline).want()
	b.at(3*day-1).backup(folderA, "target", restic.Offline).want()
	b.at(3*day).backup(folderA, "target", restic.Offline).want(aStale)
	b.at(day).backup(folderA, "target", restic.Offline).want() // not solved by it
	b.at(9*day).backup(folderA, "target", restic.Offline).want()
	b.solve("target").backup(folderA, "", 0).want(solved + aStale)
}

// fakeRepo is a repository for the engine, where backups fail with what fail
// returns and nothing else does.
type fakeRepo struct {
	engine.Repo
	fail func(folder string) error
}

func (r fakeRepo) Backup(_ context.Context, folder string, _ []string) (restic.BackupResult, error) {
	return restic.BackupResult{SnapshotID: "1"}, r.fail(folder)
}

// run does passes of the engine with a flush after each, as Run does, and returns
// the mails that were sent.
func (b *bench) run(from, to, step time.Duration, fail func(folder string) error) []sentMail {
	b.t.Helper()
	b.mails = nil
	e := &engine.Engine{
		Cfg: &config.Config{Folders: b.Folders}, State: b.State, StatePath: filepath.Join(b.t.TempDir(), "state.json"),
		Repo: fakeRepo{fail: fail}, Now: b.Now, Report: b.Report,
	}
	for after := from; after < to; after += step {
		b.at(after)
		s := b.State
		s.LastForget, s.LastPrune, s.LastCheck, s.LastTrial = b.now, b.now, b.now, b.now
		if err := e.Tick(b.t.Context()); err != nil {
			b.t.Fatal(err)
		}
		b.Flush(b.t.Context())
	}
	return b.mails
}

func works(string) error { return nil }

func offline(string) error { return &restic.Error{Kind: restic.Offline, Message: "timed out"} }

// A laptop that was closed for two weeks backs up before it complains.
func TestLaptopAfterLongPause(t *testing.T) {
	for name, restart := range map[string]bool{"sleep": false, "restart": true} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			if mails := b.run(0, 10*time.Minute, time.Minute, works); len(mails) != 0 {
				t.Errorf("mails %q", mails)
			}
			const wake = 14 * day
			b.mailErr = errors.New("no such host")
			if mails := b.run(wake, wake+time.Minute, time.Minute, offline); len(mails) != 0 || b.attempts == 0 {
				t.Errorf("mails %q after %d attempts", mails, b.attempts)
			}
			if restart {
				a := *b.Alerter
				b.Alerter = &Alerter{State: a.State, Cfg: a.Cfg, Folders: a.Folders, Mail: a.Mail, Now: a.Now, Host: a.Host}
			}
			// Mail works at once, but the engine waits before it tries again.
			b.mailErr = nil
			if mails := b.run(wake+time.Minute, wake+2*hour, time.Minute, works); len(mails) != 0 {
				t.Errorf("mails %q", mails)
			}
			if len(b.State.Problems) != 0 {
				t.Errorf("left %+v", b.State.Problems)
			}

			if mails := b.run(wake+2*hour, wake+16*day, 20*time.Minute, works); len(mails) != 0 {
				t.Errorf("mails %q", mails)
			}
		})
	}
}

func TestStaleWithEngine(t *testing.T) {
	b := newBench(t)
	b.Folders = append(b.Folders, config.Folder{Path: "/c", Every: 12 * hour}, config.Folder{Path: "/weekly", Every: 7 * day})
	b.run(0, day, 10*time.Minute, works)
	mails := b.run(day, 5*day, 10*time.Minute, offline)
	if len(mails) != 1 {
		t.Errorf("%d mails: %q", len(mails), mails)
	}
	mails = b.run(5*day, 6*day, 10*time.Minute, works)
	if len(mails) != 1 || !strings.Contains(mails[0].subject, solved) || len(b.State.Problems) != 0 {
		t.Errorf("mails %q, left %+v", mails, b.State.Problems)
	}

	// Only one folder gets through.
	mails = b.run(6*day, 12*day, 10*time.Minute, func(folder string) error {
		if folder == folderA {
			return offline(folder)
		}
		return nil
	})
	if len(mails) != 1 || !strings.Contains(mails[0].subject, folderA) {
		t.Errorf("mails %q", mails)
	}
}

// Backups that succeed do not show that the cleanup works, so they must not keep
// its failure silent for ever.
func TestCleanupFailsWhileBackupsSucceed(t *testing.T) {
	for _, problem := range []string{"repository", "trial"} {
		b := newBench(t).fail(problem, restic.Locked)
		for d := range 3 {
			b.at(time.Duration(d)*day).lastSuccess(folderA, b.now).fail(problem, restic.Locked).want()
		}
		b.at(3*day).lastSuccess(folderA, b.now).Flush(t.Context())
		if len(b.mails) != 1 {
			t.Errorf("%s: %d mails", problem, len(b.mails))
		}
	}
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
	if want := []int{0, 1, 3, 7, 21, 35, 49}; !slices.Equal(got, want) {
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

// It begins again before the mail about its solution was sent.
func TestBackBeforeSolvedMail(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected).want(loginRejected)
	b.mailErr = errors.New("no route to host")
	b.at(hour).solve("target").Flush(t.Context())
	b.mailErr = nil
	b.at(2*hour).fail("target", restic.AuthRejected).want()
	b.at(3 * hour).solve("target").want(solved + loginRejected)
}

// Damage is open until the user resumes the cleanup, whatever fails after it.
func TestDamageIsNotHidden(t *testing.T) {
	b := newBench(t)
	b.State.CleanupPaused, b.State.Damage = true, []string{"repository"}
	b.mailErr = errors.New("no route to host")
	b.fail("repository", restic.Damaged).Flush(t.Context())
	b.mailErr = nil
	b.at(hour).fail("repository", restic.Locked).want(damaged)
	b.wantText("message 11 (exit code 1)")

	b.State.CleanupPaused, b.State.Damage = false, nil
	b.fail("repository", restic.NoRepository).want("the backups are gone from the backup storage")
}

func TestDamageText(t *testing.T) {
	for problem, title := range map[string]string{
		"repository": damaged, "trial": "a trial restore shows that backups are damaged",
	} {
		b := newBench(t).fail(problem, restic.Damaged).want(title)
		b.wantText("Cleanup is paused", "nothing is deleted", `"rootcellar check"`, `"rootcellar resume-cleanup"`)
	}
}

func TestSharedMail(t *testing.T) {
	b := newBench(t).fail("target", restic.AuthRejected).want(loginRejected)
	b.at(hour).fail("folder:"+folderB, restic.SourceMissing).fail("folder:"+folderA, restic.SourceMissing)
	b.fail("repository", restic.Damaged).fail("trial", restic.Unknown).solve("target")
	b.want(damaged + ", and 3 more")
	b.wantText("The backups are damaged", "message 11", folderA, "message 8", folderB, "message 8", "Solved: "+loginRejected)
	if _, ok := b.State.Problems["target"]; ok {
		t.Error("the solved problem is still there")
	}
	for problem, mailed := range map[string]bool{"repository": true, "folder:" + folderA: true, "folder:" + folderB: true, "trial": false} {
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
	b.Folders = b.Folders[1:]
	b.solve("folder:" + folderA) // the engine says so
	b.want()
	if got := slices.Collect(maps.Keys(b.State.Problems)); !slices.Equal(got, []string{"folder:" + folderB}) {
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
	if !reflect.DeepEqual(loaded.Problems, b.State.Problems) {
		t.Errorf("loaded %+v, want %+v", loaded.Problems, b.State.Problems)
	}
	b.State = loaded
	b.fail("target", restic.AuthRejected).want()
	b.solve("target").want(solved + loginRejected)
}
