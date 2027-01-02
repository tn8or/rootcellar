// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"filippo.io/age/armor"
	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/command"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/sshtest"
	"github.com/tn8or/rootcellar/internal/transfer"
)

var filePassword = regexp.MustCompile(`\b([a-z2-7]{4}-){3}[a-z2-7]{4}\b`)

// newPreparer is newWorld with a home folder and a configuration that can be exported.
// As it changes the environment, the test cannot be parallel.
func newPreparer(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.moveTo("anna")
	w.configure(w.localConfig())
	return w
}

func (w *world) localConfig() string {
	return "target: '" + filepath.Join(w.dir, "disk", "backup") + "'\nfolders: [{path: ~/Documents}]\n"
}

// moveTo gives the person another computer, with the same disk for the backups. Its
// data folder does not exist.
func (w *world) moveTo(user string) {
	w.t.Helper()
	home := filepath.Join(w.dir, user)
	w.t.Setenv("HOME", home)
	w.t.Setenv("USERPROFILE", home)
	w.docs = filepath.Join(home, "Documents")
	if err := os.MkdirAll(w.docs, 0o700); err != nil {
		w.t.Fatal(err)
	}
	w.data, w.secrets = datadir.Dir(filepath.Join(home, "data")), files(w.t.TempDir())
}

// export returns the file and its password.
func (w *world) export(texts ...string) (file, password string) {
	w.t.Helper()
	file = filepath.Join(w.t.TempDir(), "for bo.rootcellar")
	output := w.want(0, []string{"export", file}, texts...)
	shown := filePassword.FindAllString(output, -1)
	if len(shown) != 1 {
		w.t.Fatalf("%d passwords are shown:\n%s", len(shown), output)
	}
	return file, shown[0]
}

// seal makes a file from content, faster than export does.
func (w *world) seal(content transfer.Bundle) (file, password string) {
	w.t.Helper()
	content.Version = 1
	password = transfer.NewPassword()
	to, err := age.NewScryptRecipient(password)
	if err != nil {
		w.t.Fatal(err)
	}
	to.SetWorkFactor(4)
	plain, err := json.Marshal(content)
	if err != nil {
		w.t.Fatal(err)
	}
	var sealed bytes.Buffer
	outer := armor.NewWriter(&sealed)
	inner, err := age.Encrypt(outer, to)
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := inner.Write(plain); err != nil {
		w.t.Fatal(err)
	}
	if err := errors.Join(inner.Close(), outer.Close()); err != nil {
		w.t.Fatal(err)
	}
	file = filepath.Join(w.t.TempDir(), "sealed")
	w.write(file, sealed.String())
	return file, password
}

// serverSetup is a setup for a server that is not there.
func serverSetup(t *testing.T) transfer.Bundle {
	t.Helper()
	private := sshtest.NewKey(t, "ed25519")
	block, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return transfer.Bundle{
		System: runtime.GOOS,
		Config: "target: sftp://u12345@127.0.0.1:1/backup\nfolders: [{path: ~/Documents}]\n" +
			"alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n",
		RepoKey:      "daily-key",
		RepositoryID: "repository",
		RecoveryKey:  "recovery",
		SSHKey:       string(pem.EncodeToMemory(block)),
		HostKey:      strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))),
		SMTPPassword: "mail-password",
	}
}

// contents returns what is in the files of the data folder and the store. The lock says
// only which command was the last.
func (w *world) contents() map[string]string {
	w.t.Helper()
	all := map[string]string{}
	for _, dir := range []string{string(w.data), string(w.secrets)} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || d.IsDir() || d.Name() == "lock" {
				return err
			}
			b, err := os.ReadFile(path)
			all[path] = string(b)
			return err
		})
		if err != nil {
			w.t.Fatal(err)
		}
	}
	return all
}

// shown is a folder as it is in a command.
func shown(dir datadir.Dir) string {
	switch {
	case !strings.Contains(string(dir), " "):
		return string(dir)
	case runtime.GOOS == "windows":
		return `"` + string(dir) + `"`
	}
	return "'" + string(dir) + "'"
}

func wantGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s is there: %v", path, err)
	}
}

func TestExportImport(t *testing.T) {
	w := newPreparer(t)
	w.want(0, words("setup"), "Setup is done", "rootcellar run --data-dir "+shown(w.data), "rootcellar export <file> --data-dir "+shown(w.data))
	id := w.state().MachineID
	file, password := w.export("another way", string(w.data), "recovery code", "on one computer only")
	if info, err := os.Stat(file); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v, %v", info, err)
	}
	for path, content := range w.contents() {
		if strings.Contains(content, password) {
			t.Errorf("the password is in %s", path)
		}
	}
	code := w.code
	prepared := *w

	w.moveTo("bo")
	letter := filepath.Join(w.docs, "letter")
	w.write(letter, "dear me")
	w.answers = []string{" " + strings.ToUpper(strings.ReplaceAll(password, "-", " ")) + "."}
	output := w.want(0, []string{"import", file}, w.data.Config(), w.docs, "It works", "recovery code",
		file, "rootcellar run --data-dir "+shown(w.data), "nobody will be told")
	if strings.Contains(output, "restore") || strings.Contains(output, "not exist") || strings.Contains(strings.ToLower(output), password) {
		t.Errorf("import said:\n%s", output)
	}
	if st := w.state(); st.MachineID == id || st.MachineID == "" || !st.RecoveryConfirmed {
		t.Errorf("state %+v, and the preparer has the ID %s", st, id)
	}
	w.want(0, words("backup"), "1 new")
	restored := filepath.Join(w.dir, "restored")
	w.want(0, []string{"restore", "latest", letter, "--to", restored})
	w.wantFile(filepath.Join(restored, "letter"), "dear me")
	bo := w.docs

	// The prepared folder has no backups of its own, but the other computer does.
	w.moveTo("anna")
	w.data, w.secrets = prepared.data, prepared.secrets
	second := filepath.Join(w.dir, "second")
	w.answers = []string{"no"}
	w.want(1, []string{"export", second}, "already backups", "share")
	wantGone(t, second)

	// The preparer still has the way back in.
	w.moveTo("anna later")
	w.configure(w.localConfig())
	w.code = code
	w.want(0, words("setup --join"), "Setup is done")
	w.want(0, []string{"snapshots", bo}, "another computer")

	// The same file for a computer that replaces the other.
	w.moveTo("new bo")
	w.answers = []string{password}
	w.want(0, []string{"import", file}, "restore your files first", `rootcellar snapshots "`+bo+`" --data-dir `+shown(w.data))
}

// Another user, such as SYSTEM or an administrator, means the same folders with ~.
func TestAnotherUserReadsTilde(t *testing.T) {
	w := newPreparer(t)
	w.setUp()
	home := filepath.Dir(w.docs)
	w.write(filepath.Join(w.docs, "letter"), "dear me")

	system := filepath.Join(w.dir, "system")
	t.Setenv("HOME", system)
	t.Setenv("USERPROFILE", system)
	w.want(0, words("setup"), "already set up")
	w.want(0, words("backup ~/Documents"), w.docs+" was backed up")
	w.want(0, words("snapshots ~/Documents"), "Snapshot")
	w.want(0, words("restore latest ~/Documents/letter --to ~/restored"))
	w.wantFile(filepath.Join(home, "restored", "letter"), "dear me")
	w.want(0, words("export ~/file"), filepath.Join(home, "file"))
	wantGone(t, system)
}

func TestExportRefuses(t *testing.T) {
	w := newPreparer(t)
	file := filepath.Join(w.dir, "file")
	refuse := func(texts ...string) {
		t.Helper()
		output := w.want(1, []string{"export", file}, texts...)
		wantGone(t, file)
		if filePassword.MatchString(output) {
			t.Errorf("a password is shown:\n%s", output)
		}
	}
	refuse("rootcellar setup")
	w.answers = []string{"1", "2", "3", "4", "5"} // the code is not confirmed
	w.want(1, words("setup"))
	refuse("rootcellar setup")
	w.setUp()

	good := w.localConfig()
	w.configure(good + "exclude:\n  - '" + filepath.Join(w.docs, "*.tmp") + "'\n")
	refuse(w.data.Config(), "line 4:", filepath.Join(w.docs, "*.tmp"), "~/Documents/*.tmp")
	w.configure(strings.Replace(good, "~/Documents", "'"+w.docs+"'", 1))
	refuse("line 2:", w.docs, "~/Documents")
	w.configure(good + "alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n")
	refuse("setup --mail-password")
	w.configure(good + "future: 1\n")
	refuse("future")
	w.configure(good)

	w.write(file, "mine")
	w.want(1, []string{"export", file}, file, "already")
	w.wantFile(file, "mine")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}

	// What JSON would change is found when the file is read back.
	w.configure(good + "alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n")
	if err := w.secrets.Set(secrets.SMTPPassword, "sm\xf8r"); err != nil {
		t.Fatal(err)
	}
	refuse("UTF-8")
	w.configure(good)

	// Stopped when the file is there, but its password is not shown yet.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ; ctx.Err() == nil; time.Sleep(time.Millisecond) {
			if _, err := os.Lstat(file); err == nil {
				cancel()
			}
		}
	}()
	if code, output := w.run(ctx, "export", file); code != 1 || ctx.Err() == nil || filePassword.MatchString(output) {
		t.Errorf("exit code %d:\n%s", code, output)
	}
	wantGone(t, file)

	disk := filepath.Join(w.dir, "disk")
	if err := os.Rename(disk, disk+"2"); err != nil {
		t.Fatal(err)
	}
	refuse("connected")
}

func TestExportOfUsedSetup(t *testing.T) {
	w := newPreparer(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp().want(0, words("backup"))
	file := filepath.Join(w.dir, "file")
	for _, answer := range []string{"no", "y", ""} {
		w.answers = []string{answer}
		w.want(1, []string{"export", file}, "already backups", "share")
		wantGone(t, file)
	}
	w.answers = []string{"yes"}
	w.export()
}

func TestImportRefuses(t *testing.T) {
	w := newWorld(t)
	b := serverSetup(t)
	file, password := w.seal(b)
	refuse := func(file string, answers []string, texts ...string) {
		t.Helper()
		before := w.contents()
		w.answers = answers
		output := w.want(1, []string{"import", file}, texts...)
		if after := w.contents(); !maps.Equal(before, after) {
			t.Errorf("before %q, after %q", before, after)
		}
		if strings.Contains(output, "delete") || strings.Contains(output, password) || strings.Contains(output, "mail-password") || len(w.answers) != 0 {
			t.Errorf("answers left %q, output:\n%s", w.answers, output)
		}
	}

	w.moveTo("bo")
	wrong := []string{"1", "", transfer.NewPassword(), "4", "5"}
	refuse(file, wrong, "4 times more", "1 time more", "damaged", "Nothing was changed")
	sealed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(w.dir, "other")
	w.write(other, string(sealed[:len(sealed)-90]))
	refuse(other, []string{password}, "damaged", "Nothing was changed")
	w.write(other, "a letter")
	refuse(other, nil, "not a file from rootcellar export")
	w.write(other, string(sealed)+strings.Repeat("\n", transfer.MaxSize))
	refuse(other, nil, "not a file from rootcellar export")
	refuse(filepath.Join(w.dir, "nothing"), nil, "there is no file "+filepath.Join(w.dir, "nothing"), "Check its name and folder")

	for text, change := range map[string]func(*transfer.Bundle){
		"plan9":          func(b *transfer.Bundle) { b.System = "plan9" },
		"future":         func(b *transfer.Bundle) { b.Config += "future: 1\n" },
		"must not be in": func(b *transfer.Bundle) { b.Config = "target: ~/a/b\nfolders: [{path: ~/a}]\n" },
		"own files": func(b *transfer.Bundle) {
			b.Config = "target: sftp://u12345@127.0.0.1:1/backup\nfolders: [{path: ~/data}]\n"
		},
		"not complete":  func(b *transfer.Bundle) { b.RepoKey = "" },
		"not complete ": func(b *transfer.Bundle) { b.SSHKey = "" },
		"host key":      func(b *transfer.Bundle) { b.HostKey = "ssh-ed25519 ?" },
		"SSH key":       func(b *transfer.Bundle) { b.SSHKey = "?" },
	} {
		changed := b
		change(&changed)
		file, password := w.seal(changed)
		refuse(file, []string{password}, strings.TrimSpace(text), "Nothing was changed")
	}
	wantGone(t, string(w.data))

	// Another setup.
	key := "ssh/id_ed25519"
	for name, content := range map[string]string{
		"config.yaml": "# mine\n" + b.Config,
		"state.json":  `{"Version": 1, "MachineID": "a", "RecoveryConfirmed": true, "RepositoryID": "another", "RecoveryKey": "recovery"}`,
		key:           serverSetup(t).SSHKey,
		"repo-key":    "another-key",
	} {
		w.moveTo("bo with " + filepath.Base(name))
		if err := errors.Join(w.data.Create(), os.MkdirAll(w.data.SSH(), 0o700)); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(string(w.data), filepath.FromSlash(name))
		shown := path
		switch name {
		case key:
			shown = "another SSH key in " + w.data.SSH()
		case "repo-key":
			path, shown = filepath.Join(string(w.secrets), name), "key to other backups"
		}
		w.write(path, content)
		refuse(file, []string{password}, "already has a setup", shown, "Nothing was changed", "Ask the person", "move the folder", string(w.data))
	}
	w.moveTo("bo with newer")
	w.configure("")
	if err := os.Remove(w.data.Config()); err != nil {
		t.Fatal(err)
	}
	w.write(w.data.State(), `{"Version": 2}`)
	refuse(file, []string{password}, "newer version", "Nothing was changed")
}

func TestImportOverExample(t *testing.T) {
	w := newWorld(t)
	b := serverSetup(t)
	file, password := w.seal(b)
	w.moveTo("bo")
	w.want(1, words("setup"), "example", "rootcellar setup --data-dir "+shown(w.data))
	w.answers = []string{password}
	w.want(1, []string{"import", file}, "The setup is in place")
	w.wantFile(w.data.Config(), b.Config)

	w.moveTo("eve")
	w.want(1, words("setup"), "example")
	text, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.write(w.data.Config(), string(text)+"\n")
	w.answers = []string{password}
	w.want(1, []string{"import", file}, "already has a setup")
}

// Whatever an import that was cut off has written, the next one goes on from there.
func TestImportAgain(t *testing.T) {
	w := newWorld(t)
	b := serverSetup(t)
	file, password := w.seal(b)
	w.moveTo("bo")
	again := func() map[string]string {
		t.Helper()
		w.answers = []string{password}
		// The server is not there, but everything is in place.
		w.want(1, []string{"import", file}, "The setup is in place")
		return w.contents()
	}
	all := again()
	order := []string{filepath.Join(w.data.SSH(), "id_ed25519"), filepath.Join(w.data.SSH(), "known_hosts"),
		filepath.Join(string(w.secrets), secrets.RepoKey), filepath.Join(string(w.secrets), secrets.SMTPPassword),
		w.data.State(), w.data.Config()}
	for _, path := range order {
		if all[path] == "" {
			t.Fatalf("%s is missing: %q", path, all)
		}
	}
	if all[order[2]] != b.RepoKey || all[order[3]] != b.SMTPPassword || all[order[5]] != b.Config {
		t.Errorf("in place: %q", all)
	}
	id := w.state().MachineID
	for n := range order {
		for _, path := range order[n:] {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		got := again()
		for i, path := range order {
			if path != w.data.State() && got[path] != all[path] {
				t.Errorf("after %d files, %s has %q, want %q", n, order[i], got[path], all[path])
			}
		}
		// A state that was written is kept, and with it the ID of the computer.
		if st := w.state(); !st.RecoveryConfirmed || st.RepositoryID != b.RepositoryID || st.RecoveryKey != b.RecoveryKey || (st.MachineID == id) != (n > 4) {
			t.Errorf("after %d files: state %+v", n, st)
		}
		id = w.state().MachineID
	}

	// What the person has changed since is not set back.
	if err := w.secrets.Set(secrets.SMTPPassword, "a newer one"); err != nil {
		t.Fatal(err)
	}
	pinned := strings.Replace(all[order[1]], strings.Fields(b.HostKey)[1], strings.Fields(serverSetup(t).HostKey)[1], 1)
	w.write(order[1], pinned)
	if got := again(); got[order[3]] != "a newer one" || got[order[1]] != pinned || w.state().MachineID != id {
		t.Errorf("a finished import was changed: %q", got)
	}
}

func TestImportOffline(t *testing.T) {
	w := newPreparer(t)
	w.setUp()
	file, password := w.export()
	disk := filepath.Join(w.dir, "disk")
	if err := os.Rename(disk, disk+"2"); err != nil {
		t.Fatal(err)
	}
	// The second computer finds the backups of the first.
	for _, tt := range []struct{ user, ending string }{{"bo", "Start the backups"}, {"eve", "restore your files first"}} {
		w.moveTo(tt.user)
		w.write(filepath.Join(w.docs, "a"), "a")
		w.answers = []string{password}
		output := w.want(1, []string{"import", file}, "The setup is in place", "not finished", "connected",
			"No backups are made yet", "import the same file again", "Keep the file", w.data.Config())
		if strings.Contains(output, "It works") || strings.Contains(output, "keeps trying") || strings.Contains(output, "rootcellar backup") {
			t.Errorf("it says:\n%s", output)
		}
		if err := os.Rename(disk+"2", disk); err != nil {
			t.Fatal(err)
		}
		w.answers = []string{password}
		w.want(0, []string{"import", file}, "It works", "Delete the file", tt.ending, "rootcellar run --data-dir "+shown(w.data))
		w.want(0, words("backup"), "1 new")
		if err := os.Rename(disk, disk+"2"); err != nil {
			t.Fatal(err)
		}
	}
}

// The key in the file is no longer one of the repository, or that was made anew.
func TestImportOfOldFile(t *testing.T) {
	w := newPreparer(t)
	w.setUp()
	key, err := w.secrets.Get(secrets.RepoKey)
	if err != nil {
		t.Fatal(err)
	}
	good := transfer.Bundle{System: runtime.GOOS, Config: w.localConfig(), RepoKey: key,
		RepositoryID: w.state().RepositoryID, RecoveryKey: w.state().RecoveryKey}
	w.moveTo("bo")
	w.write(filepath.Join(w.docs, "a"), "a")
	otherKey, otherID := good, good
	otherKey.RepoKey, otherID.RepositoryID = "another", "another"
	otherKey.Config += "alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n"
	otherKey.SMTPPassword = "from the file"
	reject := func(file, password string) {
		t.Helper()
		w.answers = []string{password}
		output := w.want(1, []string{"import", file}, "no longer valid", "Ask the person", "new file")
		if strings.Contains(output, "--join") || strings.Contains(output, "The setup is in place") {
			t.Errorf("it says:\n%s", output)
		}
	}
	// What was there before is there again.
	if err := w.secrets.Set(secrets.SMTPPassword, "my own"); err != nil {
		t.Fatal(err)
	}
	for _, b := range []transfer.Bundle{otherKey, otherID} {
		reject(w.seal(b))
		for _, path := range []string{w.data.Config(), w.data.State(), w.data.HomeFile(), filepath.Join(string(w.secrets), secrets.RepoKey)} {
			wantGone(t, path)
		}
		w.wantFile(filepath.Join(string(w.secrets), secrets.SMTPPassword), "my own")
	}
	if err := w.secrets.Delete(secrets.SMTPPassword); err != nil {
		t.Fatal(err)
	}
	// The same when an import without the disk had put it in place.
	disk := filepath.Join(w.dir, "disk")
	if err := os.Rename(disk, disk+"2"); err != nil {
		t.Fatal(err)
	}
	file, password := w.seal(otherKey)
	w.answers = []string{password}
	w.want(1, []string{"import", file}, "not finished")
	if err := os.Rename(disk+"2", disk); err != nil {
		t.Fatal(err)
	}
	reject(file, password)
	for path, content := range w.contents() {
		if strings.Contains(content, otherKey.RepoKey) || strings.Contains(content, otherKey.SMTPPassword) || path == w.data.State() {
			t.Errorf("%s is left", path)
		}
	}

	// So a new file can be used at once.
	file, password = w.seal(good)
	w.answers = []string{password}
	w.want(0, []string{"import", file}, "It works")
	w.want(0, words("backup"))

	// A setup that has made backups is never removed. If its key is revoked, the recovery
	// code gives it a new one.
	repo := func(password string) *restic.Repo {
		return &restic.Repo{R: &restic.Runner{Bin: os.Getenv("RESTIC_BIN"), Repo: filepath.Join(disk, "backup"), Password: password, CacheDir: t.TempDir()}}
	}
	keys, err := repo(key).Keys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.Current {
			if err := repo(w.code).RemoveKey(t.Context(), k.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	before := w.contents()
	w.answers = []string{password}
	output := w.want(1, []string{"import", file}, "recovery code", "person who made the file", "rootcellar setup --join --data-dir "+shown(w.data))
	if strings.Contains(output, "new file") {
		t.Errorf("a new file would be refused, but it says:\n%s", output)
	}
	if after := w.contents(); !maps.Equal(before, after) {
		t.Errorf("before %q, after %q", before, after)
	}
	w.want(0, words("setup --join"), "Setup is done")
	w.want(0, words("backup"))
}

// Import tells the person to change the configuration and to import the file again.
func TestImportAfterEdit(t *testing.T) {
	w := newPreparer(t)
	w.setUp()
	key, err := w.secrets.Get(secrets.RepoKey)
	if err != nil {
		t.Fatal(err)
	}
	plain := w.localConfig()
	missing := filepath.Join(w.dir, "Not here")
	b := transfer.Bundle{System: runtime.GOOS, RepoKey: key, SMTPPassword: "from the file",
		RepositoryID: w.state().RepositoryID, RecoveryKey: w.state().RecoveryKey}
	b.Config = strings.Replace(plain, "{path: ~/Documents}", "{path: ~/Documents}, {path: '"+missing+"'}", 1)
	revoked := b
	revoked.RepoKey = "revoked"
	disk := filepath.Join(w.dir, "disk")
	file, password := "", ""
	again := func(code int, texts ...string) string {
		t.Helper()
		w.answers = []string{password}
		return w.want(code, []string{"import", file}, texts...)
	}
	online := func(user string, b transfer.Bundle, edit func()) {
		t.Helper()
		if err := os.Rename(disk, disk+"2"); err != nil {
			t.Fatal(err)
		}
		w.moveTo(user)
		file, password = w.seal(b)
		again(1, "not finished", missing, "change the configuration")
		edit()
		if err := os.Rename(disk+"2", disk); err != nil {
			t.Fatal(err)
		}
	}
	refuse := func(config string, texts ...string) {
		t.Helper()
		w.write(w.data.Config(), config)
		before := w.contents()
		output := again(1, append(texts, w.data.Config(), "Nothing was changed", "import the same file again")...)
		if strings.Contains(output, "move the folder") || !maps.Equal(before, w.contents()) {
			t.Errorf("before %q, after %q, output:\n%s", before, w.contents(), output)
		}
	}

	removed := "# mine\n" + plain
	online("bo", b, func() {
		refuse(plain+"folder: x\n", `unknown setting "folder"`)
		elsewhere := filepath.Join(w.dir, "elsewhere")
		refuse(strings.Replace(plain, filepath.Join(disk, "backup"), elsewhere, 1), "another target", elsewhere, filepath.Join(disk, "backup"))
		w.write(w.data.Config(), removed)
	})
	if output := again(0, "It works", "Start the backups", "rootcellar run"); strings.Contains(output, missing) {
		t.Errorf("it is not about the configuration that is there:\n%s", output)
	}
	w.wantFile(w.data.Config(), removed)

	mail := plain + "alert: {mail_to: me@example.com, smtp_host: mail.example.com, smtp_user: me}\n"
	online("eve", b, func() {
		w.write(w.data.Config(), mail)
		if err := w.secrets.Delete(secrets.SMTPPassword); err != nil {
			t.Fatal(err)
		}
	})
	for _, stored := range []string{"from the file", "my own"} {
		if output := again(0, "It works", "Start the backups"); strings.Contains(output, "nobody will be told") {
			t.Errorf("it says:\n%s", output)
		}
		w.wantFile(w.data.Config(), mail)
		if stored == "my own" {
			w.wantFile(filepath.Join(string(w.secrets), secrets.SMTPPassword), stored)
		} else if err := w.secrets.Set(secrets.SMTPPassword, "my own"); err != nil {
			t.Fatal(err)
		}
	}

	// What the person has written is kept when the file turns out to be old.
	online("kim", revoked, func() { w.write(w.data.Config(), removed) })
	again(1, "no longer valid", "new file", w.data.Config()+".old")
	wantGone(t, w.data.Config())
	w.wantFile(w.data.Config()+".old", removed)
	file, password = w.seal(b)
	again(0, "It works")
}

func TestImportNamesMissingFolders(t *testing.T) {
	w := newWorld(t)
	b := serverSetup(t)
	missing := filepath.Join(w.dir, "Not here")
	b.Config = fmt.Sprintf("target: sftp://u12345@127.0.0.1:1/backup\nfolders: [{path: ~/Documents}, {path: '%s'}]\n", missing)
	file, password := w.seal(b)
	w.moveTo("bo")
	w.answers = []string{password}
	output := w.want(1, []string{"import", file}, "not exist", missing)
	if _, warned, _ := strings.Cut(output, "not exist"); strings.Contains(warned, w.docs) {
		t.Errorf("a folder that is there is among the missing:\n%s", output)
	}
}

func TestImportFromOtherSystem(t *testing.T) {
	other := map[string]string{"darwin": "windows", "windows": "darwin", "linux": "darwin"}[runtime.GOOS]
	if other == "" {
		t.Skip("a setup only moves between macOS, Windows and Linux")
	}
	w := newWorld(t)
	b := serverSetup(t)
	b.System = other
	b.Config = "target: sftp://u12345@127.0.0.1:1/backup\nfolders: [{path: ~/Documents}]\n"
	file, password := w.seal(b)
	w.moveTo("bo")
	w.answers = []string{password}
	w.want(1, []string{"import", file}, "whole home folder", filepath.Dir(w.docs), "The setup is in place")

	b.Config = w.localConfig()
	file, password = w.seal(b)
	w.moveTo("eve")
	w.answers = []string{password}
	w.want(1, []string{"import", file}, "must go to a server", "Nothing was changed")
}

// With --data-dir, the secrets are files in that folder, and never in the Keychain.
func TestDataDirSecrets(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	p := command.New()
	p.Restic = testRestic
	store := p.Secrets
	p.Secrets = func(dir string, inFolder bool) secrets.Store {
		if !inFolder {
			t.Error("the store does not get to know about --data-dir")
		}
		return store(dir, inFolder)
	}
	screen := &terminal{w: w}
	p.In, p.Out, p.Err = screen, screen, screen
	if code := p.Main(t.Context(), []string{"setup", "--data-dir", string(w.data)}); code != 0 {
		t.Fatalf("exit code %d:\n%s", code, screen)
	}
	if _, err := os.Stat(filepath.Join(w.data.Secrets(), secrets.RepoKey)); err != nil {
		t.Error(err)
	}
	if store(w.data.Secrets(), false) != secrets.Default(w.data.Secrets()) {
		t.Error("without --data-dir, it is not the store of this system")
	}
}
