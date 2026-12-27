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
	problems := []string{"target", "repository", "trial", "local-disk", "folder:" + folderA}
	// Beyond the last one are those that are added later. They must not be silent.
	for kind := restic.Unknown; kind <= restic.LocalDiskFull+3; kind++ {
		for _, problem := range problems {
			b := newBench(t).fail(problem, kind)
			b.Flush(t.Context())
			if got, want := len(b.mails) == 1, slices.Contains(atOnce, kind); got != want {
				t.Errorf("%s with kind %d: mail at once %v, want %v", problem, kind, got, want)
			}
			b.at(3 * day).Flush(t.Context())
			if len(b.mails) != 1 {
				t.Errorf("%s with kind %d: %d mails after 3 days", problem, kind, len(b.mails))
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

func TestOfflineWaitsThreeDays(t *testing.T) {
	b := newBench(t).lastSuccess(folderA, start.Add(-day)).lastSuccess(folderB, start)
	b.at(4*hour).fail("target", restic.Offline).want()
	b.at(2*day+23*hour).fail("target", restic.Offline).want()
	b.at(3 * day).want(unreachable)
	b.wantText("Last successful backup: Sunday 27 December 2026 at 10:00")
	b.at(9*day).fail("target", restic.Offline).want()
	b.at(9 * day).solve("target").want(solved + unreachable)
}

func TestNoSuccessFor(t *testing.T) {
	a, target := "folder:"+folderA, "target"
	for name, tc := range map[string]struct {
		problem string
		a, b    time.Duration // the last successes before start; 0 means never
		mailAt  time.Duration
	}{
		"folder":                 {a, 1 * day, 2 * day, 2 * day},
		"folder, never":          {a, 0, 1 * day, 3 * day},
		"folder, long ago":       {a, 9 * day, 1 * day, 0},
		"folder, in the future":  {a, -9 * day, 1 * day, 3 * day},
		"shared, newest counts":  {target, 9 * day, 1 * day, 2 * day},
		"shared, never":          {target, 0, 0, 3 * day},
		"shared, one never":      {target, 0, 2 * day, 1 * day},
		"shared, in the future":  {target, 9 * day, -9 * day, 3 * day},
		"shared, just succeeded": {target, 9 * day, time.Second, 3*day - time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			if tc.a != 0 {
				b.lastSuccess(folderA, start.Add(-tc.a))
			}
			if tc.b != 0 {
				b.lastSuccess(folderB, start.Add(-tc.b))
			}
			// A folder that is no longer backed up does not count.
			b.lastSuccess("/removed", start.Add(-time.Second))
			b.fail(tc.problem, restic.Offline)
			if tc.mailAt > 0 {
				b.at(tc.mailAt - time.Second).want()
			}
			if b.at(tc.mailAt).Flush(t.Context()); len(b.mails) != 1 {
				t.Errorf("no mail after %v", tc.mailAt)
			}
		})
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

func TestSolvedBeforeMail(t *testing.T) {
	b := newBench(t).lastSuccess(folderA, start)
	b.at(hour).fail("target", restic.Offline).want()
	b.at(2 * day).solve("target").want()
	b.at(9 * day).want()

	b.fail("repository", restic.NoRepository).solve("repository").want()
	b.solve("trial").want() // never reported
	if len(b.State.Problems) != 0 {
		t.Errorf("left %+v", b.State.Problems)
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
	if want := []int{0, 1, 3, 8, 23, 38, 53}; !slices.Equal(got, want) {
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

func TestKindChanges(t *testing.T) {
	// Not mailed yet, so the newest kind decides.
	b := newBench(t).lastSuccess(folderA, start)
	b.fail("target", restic.Offline).want()
	b.at(hour).fail("target", restic.AuthRejected).want(loginRejected)
	b.at(2*hour).fail("target", restic.Offline).want()
	b.at(9 * day).want() // it was mailed, and this is not worse
	b.fail("target", restic.AuthRejected).want()
	b.solve("target").want(solved + loginRejected)

	b = newBench(t).lastSuccess(folderA, start)
	b.mailErr = errors.New("no route to host")
	b.fail("target", restic.AuthRejected).Flush(t.Context())
	b.mailErr = nil
	b.at(hour).fail("target", restic.Offline).want()
	b.at(3 * day).want(unreachable)

	// Mailed, and now something needs action.
	b.fail("target", restic.AuthRejected).want(loginRejected)
	b.at(4*day).fail("target", restic.AuthRejected).want()
	// The user can act on the login and then not know about this.
	b.fail("target", restic.TargetFull).want(storageFull)
	b.fail("target", restic.AuthRejected).want()
	b.fail("target", restic.Offline).want()
	b.at(9 * day).want()
	b.solve("target").want(solved + storageFull)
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
	b := newBench(t).lastSuccess(folderA, start)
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
	b := newBench(t).at(900*day).fail("target", restic.Offline)
	b.at(0).want()
	b.at(3*day - 1).want()
	b.at(3 * day).want(unreachable)

	b = newBench(t).at(900*day).failingFiles(folderA, map[string]time.Time{"/x": start.Add(890 * day)}).want(aFiles)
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
