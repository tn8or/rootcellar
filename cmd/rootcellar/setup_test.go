// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/secrets"
)

func TestSetupWritesExample(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.data = datadir.Dir(filepath.Join(w.dir, "new"))
	w.want(1, words("setup"), w.data.Config())
	b, err := os.ReadFile(w.data.Config())
	if err != nil || !strings.Contains(string(b), "u12345") {
		t.Fatalf("the example is %q, %v", b, err)
	}
	w.write(w.data.Config(), "folders: [")
	w.want(1, words("setup"), "config.yaml")
	w.wantFile(w.data.Config(), "folders: [")
}

func TestSetupNeedsParentFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.configure("target: '" + filepath.Join(w.dir, "unplugged", "backup") + "'\nfolders: [{path: '" + w.docs + "'}]\n")
	w.want(1, words("setup"), "unplugged")
	if _, err := os.Stat(filepath.Join(w.dir, "unplugged")); err == nil {
		t.Error("the folder was made")
	}
}

func TestWrongRecoveryCode(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.answers = []string{"wrong", "", "AAAA-AAAA-AAAA-AAAA-AAAA-AAAA-AAAA", "no"}
	output := w.want(0, words("setup"), "Setup is done")
	if n := len(recoveryCode.FindAllString(output, -1)); n != 1 {
		t.Errorf("%d codes were shown, want 1", n)
	}
	first := w.code

	w.answers = []string{"1", "2", "3", "4", "5"}
	w.want(1, words("new-code"), "old")
	if len(w.answers) != 0 || w.code == first {
		t.Errorf("answers left %q, code changed %v", w.answers, w.code != first)
	}
	w.want(0, words("new-code"))
	if strings.Contains(w.want(0, words("status")), w.code) {
		t.Error("the code is in the status")
	}
	// It is in no file.
	filepath.WalkDir(w.dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), w.code) {
				t.Errorf("the code is in %s", path)
			}
		}
		return nil
	})
}

func TestNewRepository(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	if err := os.RemoveAll(filepath.Join(w.dir, "disk", "backup")); err != nil {
		t.Fatal(err)
	}
	w.want(1, words("setup"), "--new-repository")
	w.answers = []string{"y"}
	w.want(1, words("setup --new-repository"))
	w.want(0, words("setup --new-repository"), "Setup is done")
	w.want(0, words("backup"))
	w.want(2, words("setup --new-repository --join"))
}

// Two sets of backups are used in turn. What is known about one is wrong for the other.
func TestOtherRepository(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.setUp().want(0, words("backup"))
	first := w.code
	w.configure(strings.Replace(string(b), "backup", "another", 1))
	w.want(0, words("setup --new-repository"), "Setup is done")
	w.want(0, words("backup"))
	w.want(0, words("status"), "just now")

	w.configure(string(b))
	w.want(0, words("setup"), "other backups than", "Setup is done")
	if w.want(0, words("status"), "Last backup: never"); w.code == first {
		t.Error("there is no new code")
	}
	w.want(0, words("backup"))
	w.want(0, words("setup"), "already set up")
	w.want(0, words("status"), "just now")
	w.code = first // which no longer works, so it is not the one for joining
	w.configure(strings.Replace(string(b), "backup", "another", 1))
	w.want(1, words("setup --join"), "not the right recovery code")
	w.configure(string(b))
	w.want(0, words("status"), "just now")
}

func TestMailPassword(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.setUp()
	w.configure(string(b) + "alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n")
	stored := func(want string) {
		t.Helper()
		if got, err := w.secrets.Get(secrets.SMTPPassword); err != nil || got != want {
			t.Errorf("stored %q, %v, want %q", got, err, want)
		}
	}
	w.answers = []string{" pass word "}
	if output := w.want(0, words("setup"), "mail.example.com"); strings.Contains(output, "pass word") {
		t.Error("the password is shown")
	}
	stored(" pass word ")
	w.answers = []string{"unused"}
	w.want(0, words("setup"))
	stored(" pass word ")
	w.want(0, words("setup --mail-password"))
	stored("unused")
}

// Without the password, no mail can be sent, although the settings are there.
func TestNoMailPassword(t *testing.T) {
	// Not parallel: "run" sends the log, which all tests share, to its own screen.
	w := newWorld(t)
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.configure(string(b) + "alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n")
	warning := []string{"password", "nobody will be told", "rootcellar setup --mail-password"}
	w.onAnswer = func(question string) {
		if strings.Contains(question, "Password for the user") {
			w.answers = []string{""}
		}
	}
	w.want(0, words("setup"), warning...)
	w.want(0, words("status"), warning...)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, output := w.run(ctx, "run"); !strings.Contains(output, warning[1]) {
		t.Errorf("run said:\n%s", output)
	}
	w.onAnswer = nil
	w.answers = []string{"secret word"}
	for _, command := range []string{"setup --mail-password", "status"} {
		if output := w.want(0, words(command)); strings.Contains(output, warning[1]) || strings.Contains(output, "secret word") {
			t.Errorf("%s said:\n%s", command, output)
		}
	}
}

func TestNoMail(t *testing.T) {
	// Not parallel: "run" sends the log, which all tests share, to its own screen.
	w := newWorld(t)
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.configure(string(b) + "alert: {mail_to: me@example.com}\n")
	w.want(1, words("setup"), "alert.mail_to", "alert.smtp_host")
	w.configure(string(b))
	const warning = "nobody will be told"
	w.want(0, words("setup"), warning)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, output := w.run(ctx, "run"); !strings.Contains(output, warning) {
		t.Errorf("run said:\n%s", output)
	}
	w.configure(string(b) + "alert: {mail_to: me@example.com, smtp_host: mail.example.com}\n")
	if output := w.want(0, words("setup")); strings.Contains(output, warning) {
		t.Errorf("setup said:\n%s", output)
	}
}

func TestStopAtNewCode(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.setUp()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w.onAnswer = func(string) {
		cancel()
		time.Sleep(100 * time.Millisecond) // the person types nothing more
	}
	if code, output := w.run(ctx, "new-code"); code != 1 || !strings.Contains(output, "old recovery code still works") {
		t.Errorf("exit code %d:\n%s", code, output)
	}
}

// A setup that was cut off has made the repository, which is then used.
func TestNewRepositoryAfterUnfinishedSetup(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.answers = []string{"1", "2", "3", "4", "5"}
	w.want(1, words("setup"))
	output := w.want(0, words("setup --new-repository"), "Setup is done")
	if strings.Contains(output, "starts over") {
		t.Errorf("it says:\n%s", output)
	}
	// One that this computer has no key to is not replaced either.
	w.data, w.secrets = datadir.Dir(filepath.Join(w.dir, "data2")), files(t.TempDir())
	w.configure("target: '" + filepath.Join(w.dir, "disk", "backup") + "'\nfolders: [{path: '" + w.docs + "'}]\n")
	if output := w.want(1, words("setup --new-repository"), "setup --join"); strings.Contains(output, "starts over") {
		t.Errorf("it says:\n%s", output)
	}
}
