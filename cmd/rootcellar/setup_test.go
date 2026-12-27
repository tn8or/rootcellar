// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
