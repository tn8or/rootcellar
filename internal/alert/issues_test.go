// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

// wantIssues compares the folder and the title of each issue, and that looking
// changes nothing.
func (b *bench) wantIssues(want ...string) []Issue {
	b.t.Helper()
	before, _ := json.Marshal(b.State)
	issues := b.Issues()
	if after, _ := json.Marshal(b.State); string(after) != string(before) {
		b.t.Error("the state was changed")
	}
	var got []string
	for _, i := range issues {
		if i.Todo == "" {
			b.t.Errorf("%s: nothing to do", i.Title)
		}
		got = append(got, i.Folder+"|"+i.Title)
	}
	if !slices.Equal(got, want) {
		b.t.Errorf("issues\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	return issues
}

func TestIssues(t *testing.T) {
	b := newBench(t)
	b.Cfg = config.Alert{NoSuccessFor: 3 * day} // also without mail
	b.wantIssues()

	b.backup(folderB, "", 0)
	b.backup(folderA, engine.FolderProblem+folderA, restic.SourceMissing)
	b.fail(engine.FolderProblem+"/removed from the configuration", restic.SourceMissing)
	b.fail(engine.TargetProblem, restic.Offline)
	issues := b.wantIssues(folderA+`|the folder "`+folderA+`" is missing`, `|the backup storage cannot be reached`)
	if !strings.Contains(issues[0].Message, "message") || !issues[0].Since.Equal(start) {
		t.Errorf("issue %+v", issues[0])
	}

	b.solve(engine.TargetProblem).backup(folderA, "", 0).solve(engine.FolderProblem + folderA)
	b.wantIssues()
}

func TestIssuesOverdue(t *testing.T) {
	b := newBench(t)
	b.backup(folderA, "", 0).backup(folderB, "", 0)
	b.at(3*day - time.Second).wantIssues()
	b.at(3*day).wantIssues(
		folderA+`|the folder "`+folderA+`" has not been backed up for too long`,
		folderB+`|the folder "`+folderB+`" has not been backed up for too long`)
	// A Flush that has not run yet must not leave a solved problem behind.
	if err := b.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	b.backup(folderA, "", 0).backup(folderB, "", 0).wantIssues()
}

// The folder that stands for the Photos library is an inner matter of Rootcellar, so nobody
// sees its path: neither in what is wrong now, nor in a mail.
func TestPhotosHaveAName(t *testing.T) {
	b := newBench(t)
	b.Photos = folderB
	b.backup(folderA, "", 0).failingFiles(folderB, map[string]time.Time{folderB + "/a photo": b.now})
	issues := b.wantIssues(folderB + `|some files in the Photos library cannot be read`)
	if !strings.Contains(issues[0].Todo, "Photos") || strings.Contains(issues[0].Todo, "configuration") {
		t.Errorf("to do: %s", issues[0].Todo)
	}
	const missing, late = "the Photos library is missing", "the Photos library has not been backed up for too long"
	b.backup(folderB, engine.FolderProblem+folderB, restic.SourceMissing).want(missing)
	b.solve(engine.FolderProblem+folderB).backup(folderB, "", 0).want(solved + missing)
	// The mail about the files has the folders that a person sees, and not where they are kept.
	b.at(hour).backup(folderA, "", 0).failingFiles(folderB, map[string]time.Time{folderB + filepath.FromSlash("/2024/05/a photo"): b.now.Add(-3 * day)})
	b.want("some files in the Photos library cannot be read")
	b.wantText("The rest of the library is backed up", "Files:\n  "+filepath.FromSlash("2024/05/a photo")+"\n")
	if mail := b.mails[len(b.mails)-1]; strings.Contains(mail.body, folderB) {
		t.Errorf("the mail tells the folder:\n%s", mail.body)
	}
	b.at(2*day).backup(folderA, "", 0).failingFiles(folderB, nil)
	b.at(3 * day).wantIssues(folderB + "|" + late)
}

func TestIssuesUpkeepAndFiles(t *testing.T) {
	b := newBench(t)
	b.failingFiles(folderB, map[string]time.Time{"/data/b/open": b.now})
	b.State.Check = state.Operation{Failures: state.Failures{Count: 1, Kind: restic.Locked.String(), Text: "locked by 1", At: b.now}}
	issues := b.wantIssues(folderB+`|some files in the folder "`+folderB+`" cannot be read`, `|the check of the backups is blocked`)
	if !strings.Contains(issues[0].Message, "/data/b/open") {
		t.Errorf("issue %+v", issues[0])
	}
	// One that was reported is already there as that problem.
	b.State.Check.Failures.Newest = engine.RepositoryProblem
	b.fail(engine.RepositoryProblem, restic.WrongPassword).failingFiles(folderB, nil)
	b.wantIssues(`|this computer can no longer open the backups`)
}

func TestIssueAboutAccess(t *testing.T) {
	b := newBench(t)
	b.fail(engine.AccessProblem, restic.NoFullAccess)
	issues := b.wantIssues("|macOS does not let Rootcellar read all files")
	for _, text := range []string{
		`Open System Settings, Privacy & Security, Full Disk Access, and turn on Rootcellar. If it is not in the list, click + and choose it. If macOS offers to give access to some folders only, choose full access. Then run "rootcellar restart".`,
		"~/Library/Mail, ~/Library/Messages and ~/Library/Safari to exclude in the configuration", "also ends this message",
	} {
		if !strings.Contains(issues[0].Todo, text) {
			t.Errorf("no %q in %q", text, issues[0].Todo)
		}
	}
	// It is looked at before each backup, so a backup that runs does not make it doubtful.
	if issues[0].Retried {
		t.Errorf("issue %+v", issues[0])
	}
}

// Someone whose setup was made by another person has no code, and must get it from them.
func TestAdviceAboutRecoveryCode(t *testing.T) {
	advice := Advice(&restic.Error{Kind: restic.WrongPassword})
	for _, text := range []string{"setup --join", "made the setup for you", "has the code"} {
		if !strings.Contains(advice, text) {
			t.Errorf("%q does not say %q", advice, text)
		}
	}
	if strings.Contains(advice, "Never send the code to anyone") {
		t.Errorf("%q forbids what the other person must do", advice)
	}
}

func TestIssuesListFiles(t *testing.T) {
	b := newBench(t)
	files := map[string]time.Time{}
	for n := range 25 {
		files[fmt.Sprintf("/data/b/file-%02d", n)] = b.now
	}
	b.failingFiles(folderB, files)
	for all, want := range map[bool]int{false: 20, true: 25} {
		b.AllFiles = all
		message := b.Issues()[0].Message
		if got := strings.Count(message, "/data/b/file-"); got != want || strings.Contains(message, "and 5 more") == all {
			t.Errorf("AllFiles %v: %d files, want %d:\n%s", all, got, want, message)
		}
	}
}

// The state holds only some of the files when very many cannot be read.
func TestMoreUnreadableFilesThanListed(t *testing.T) {
	b := newBench(t)
	files := map[string]time.Time{}
	for n := range 25 {
		files[fmt.Sprintf("/data/b/file-%02d", n)] = b.now
	}
	b.failingFiles(folderB, files)
	s := b.State.Folders[folderB]
	s.Unreadable = 70
	b.State.Folders[folderB] = s
	for all, want := range map[bool]string{
		false: `and 50 more. "rootcellar status --files" lists 25 of them`,
		true:  "and 45 more, which Rootcellar keeps no list of",
	} {
		b.AllFiles = all
		if message := b.Issues()[0].Message; !strings.Contains(message, want) {
			t.Errorf("AllFiles %v: no %q in\n%s", all, want, message)
		}
	}
	b.at(3 * day).want(strings.Replace(aFiles, folderA, folderB, 1))
	if body := b.mails[0].body; !strings.Contains(body, "could not read 70 files. Rootcellar only keeps a list of 25 of them") {
		t.Errorf("the mail does not tell the real number:\n%s", body)
	}
}

// Windows does not fetch files for the background job, so their rights are not the problem.
func TestAdviceAboutCloudFiles(t *testing.T) {
	for _, tc := range []struct{ cloud, background, want bool }{
		{true, true, true}, {true, false, false}, {false, true, false},
	} {
		b := newBench(t)
		b.CloudFiles, b.ReadsOpenFiles = tc.cloud, tc.background
		b.failingFiles(folderB, map[string]time.Time{"/data/b/online": b.now})
		b.shadowed(folderB)
		const advice = "Set cloud_files to false"
		if todo := b.Issues()[0].Todo; strings.Contains(todo, advice) != tc.want || !strings.Contains(todo, "heck that Rootcellar is allowed") {
			t.Errorf("%+v: %q", tc, todo)
		}
		b.at(3 * day).want(strings.Replace(aFiles, folderA, folderB, 1))
		if body := b.mails[0].body; strings.Contains(body, advice) != tc.want {
			t.Errorf("%+v: the mail says\n%s", tc, body)
		}
	}
}

// A laptop that is never plugged in gets no backups if they wait for that, and the mail about
// it says what helps.
func TestOverdueWithoutPower(t *testing.T) {
	b := newBench(t)
	b.OnlyOnMains = true
	b.backup(folderA, "", 0).backup(folderB, "", 0)
	b.at(3 * day)
	if issues := b.Issues(); len(issues) != 2 || !strings.HasPrefix(issues[0].Todo, "Plug in this computer") {
		t.Errorf("%+v", issues)
	}
	text := ""
	for _, n := range b.dueOverdue(b.now) {
		text += n.text
	}
	b.State.Running += 2 * time.Hour // it must have had time to catch up
	for _, n := range b.dueOverdue(b.now) {
		text += n.text
	}
	if !strings.Contains(text, "What to do: Plug in this computer") {
		t.Errorf("the mail: %q", text)
	}
}
