// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
	"github.com/tn8or/rootcellar/internal/transfer"
)

// notPrinted fails the test if the app prints anything.
type notPrinted struct{ t *testing.T }

func (w notPrinted) Write(b []byte) (int, error) {
	w.t.Errorf("printed %q", b)
	return len(b), nil
}

// app returns what the window uses, for this computer.
func (w *world) app() *cli.App {
	return cli.NewApp(cli.Program{In: strings.NewReader(""), Out: notPrinted{w.t}, Err: notPrinted{w.t}, Version: "test",
		Secrets: func(string, bool) secrets.Store { return w.secrets }, Restic: w.restic, Photos: w.photos,
		Mail:    func(config.Alert, func() (string, error)) alert.Mailer { return w.mail },
		Service: service.None{}, CheckTarget: w.checkTarget}, string(w.data))
}

// wantCode compares the code of an error, and looks for texts in what it says.
func wantCode(t *testing.T, err error, code string, texts ...string) {
	t.Helper()
	if err == nil {
		if code != "" {
			t.Errorf("no error, want %q", code)
		}
		return
	}
	e := cli.Explain(err)
	if e.Code != code {
		t.Errorf("code %q, want %q: %+v", e.Code, code, e)
	}
	if e.Text == "" || e.Do == "" {
		t.Errorf("it does not say what to do: %+v", e)
	}
	for _, text := range texts {
		if !strings.Contains(e.Text+"\n"+e.Do, text) {
			t.Errorf("%q is not in %+v", text, e)
		}
	}
}

func TestAppImport(t *testing.T) {
	w := newPreparer(t)
	w.configure(w.localConfig() + "exclude: [node_modules, '*.iso']\n")
	w.setUp()
	file, password := w.export()

	w.moveTo("bo")
	w.write(filepath.Join(w.docs, "letter"), "dear me")
	a := w.app()
	preview, err := a.OpenSetup(t.Context(), file, " "+strings.ToUpper(password)+"\n")
	wantCode(t, err, "")
	if !slices.Equal(preview.Folders, []cli.PreviewFolder{{Path: w.docs}}) || preview.Converted ||
		!strings.Contains(preview.Target, filepath.Join(w.dir, "disk", "backup")) {
		t.Errorf("%+v", preview)
	}
	if left := strings.Join(preview.LeftOut, "\n"); !strings.Contains(left, "developers") || !strings.Contains(left, "*.iso") || strings.Contains(left, "node_modules,") {
		t.Errorf("left out: %q", preview.LeftOut)
	}
	if !slices.Equal(preview.Rules, []string{"node_modules", "*.iso"}) {
		t.Errorf("the rules are %q", preview.Rules)
	}
	wantGone(t, string(w.data)) // to look changes nothing

	got, err := a.UseSetup(t.Context())
	wantCode(t, err, "")
	if got.Others != nil {
		t.Errorf("backups of others: %+v", got.Others)
	}
	for path, content := range w.contents() {
		if strings.Contains(content, password) {
			t.Errorf("the password of the file is in %s", path)
		}
	}
	w.want(0, words("backup"), "1 new")

	// The file is used up, and not kept in the memory of the app.
	_, err = a.UseSetup(t.Context())
	wantCode(t, err, "no-file")

	// The next computer is told of the backups of the first.
	bo := w.docs
	w.moveTo("new bo")
	a = w.app()
	_, err = a.OpenSetup(t.Context(), file, password)
	wantCode(t, err, "")
	got, err = a.UseSetup(t.Context())
	wantCode(t, err, "")
	if got.Others == nil || got.Others.Folder != bo || got.Others.When == "" {
		t.Fatalf("backups of others: %+v", got.Others)
	}
	if h, err := a.Snapshots(t.Context(), bo); err != nil || len(h.Folders) != 1 || h.Folders[0].Folder != bo || !h.Folders[0].Other {
		t.Errorf("the pages for getting files back show %+v, %v", h, err)
	}
	// The app was closed then, and opened again.
	got, err = w.app().ResumeSetup(t.Context())
	wantCode(t, err, "")
	if got.Others == nil || got.Others.Folder != bo {
		t.Errorf("after the app was closed: %+v", got.Others)
	}
}

func TestAppImportRefuses(t *testing.T) {
	w := newWorld(t)
	b := serverSetup(t)
	file, password := w.seal(b)
	w.moveTo("bo")
	a := w.app()
	refuse := func(file, password, code string, texts ...string) {
		t.Helper()
		before := w.contents()
		_, err := a.OpenSetup(t.Context(), file, password)
		wantCode(t, err, code, texts...)
		if err != nil && strings.TrimSpace(password) != "" && strings.Contains(err.Error()+cli.Explain(err).Do, password) {
			t.Error("the error has the password")
		}
		if after := w.contents(); !maps.Equal(before, after) {
			t.Errorf("before %q, after %q", before, after)
		}
		_, err = a.UseSetup(t.Context())
		wantCode(t, err, "no-file")
	}
	refuse(file, transfer.NewPassword(), "wrong-password")
	refuse(file, " ", "wrong-password")
	letter := filepath.Join(w.dir, "letter")
	w.write(letter, "dear me")
	refuse(letter, password, "not-a-setup")
	refuse(filepath.Join(w.dir, "nothing"), password, "other", "Check its name")
	sealed, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	w.write(letter, string(sealed[:len(sealed)-90]))
	refuse(letter, password, "not-a-setup", "damaged")
	incomplete := b
	incomplete.RepoKey = ""
	broken, its := w.seal(incomplete)
	refuse(broken, its, "not-a-setup", "not complete", "Ask the person")
	wantGone(t, string(w.data))

	// Another setup is found before the person is asked to go on.
	w.configure("# mine\n" + b.Config)
	refuse(file, password, "other-setup", w.data.Config(), "Nothing was changed", "Ask the person")
}

// What is done without a connection can be done again, in the same window or the next.
func TestAppImportOffline(t *testing.T) {
	w := newPreparer(t)
	w.setUp()
	file, password := w.export()
	disk := filepath.Join(w.dir, "disk")
	away := func() {
		t.Helper()
		if err := os.Rename(disk, disk+"2"); err != nil {
			t.Fatal(err)
		}
	}
	back := func() {
		t.Helper()
		if err := os.Rename(disk+"2", disk); err != nil {
			t.Fatal(err)
		}
	}
	w.moveTo("bo")
	away()
	a := w.app()
	_, err := a.OpenSetup(t.Context(), file, password)
	wantCode(t, err, "")
	_, err = a.UseSetup(t.Context())
	wantCode(t, err, "not-reachable", "connected", "try again")
	next := w.app()
	_, err = next.ResumeSetup(t.Context())
	wantCode(t, err, "not-reachable")
	back()
	_, err = a.UseSetup(t.Context())
	wantCode(t, err, "")
	_, err = next.ResumeSetup(t.Context())
	wantCode(t, err, "")

	// Cancelled before it is known to work: the setup is in place, and can be finished.
	w.moveTo("eve")
	stopped, stop := context.WithCancel(t.Context())
	real := w.restic
	w.restic = func(ctx context.Context, dir string) (string, error) {
		stop()
		return real(ctx, dir)
	}
	a = w.app()
	_, err = a.OpenSetup(t.Context(), file, password)
	wantCode(t, err, "")
	_, err = a.UseSetup(stopped)
	wantCode(t, err, "cancelled")
	_, err = a.UseSetup(t.Context())
	wantCode(t, err, "")
}

func TestAppImportOfOldFile(t *testing.T) {
	w := newPreparer(t)
	w.setUp()
	good := transfer.Bundle{System: runtime.GOOS, Config: w.localConfig(), RepoKey: "another",
		RepositoryID: w.state().RepositoryID, RecoveryKey: w.state().RecoveryKey}
	file, password := w.seal(good)
	w.moveTo("bo")
	a := w.app()
	_, err := a.OpenSetup(t.Context(), file, password)
	wantCode(t, err, "")
	_, err = a.UseSetup(t.Context())
	wantCode(t, err, "not-a-setup", "no longer valid", "new file")
	wantGone(t, w.data.Config())
	_, err = a.UseSetup(t.Context())
	wantCode(t, err, "no-file")

	// The app was closed while the disk was away, and the file became old meanwhile.
	w.configure(w.localConfig())
	w.write(filepath.Join(string(w.secrets), secrets.RepoKey), "another")
	st := &state.State{MachineID: "m", RecoveryConfirmed: true, RepositoryID: good.RepositoryID, RecoveryKey: good.RecoveryKey}
	if err := st.Save(w.data.State()); err != nil {
		t.Fatal(err)
	}
	_, err = w.app().ResumeSetup(t.Context())
	wantCode(t, err, "not-a-setup", "file")
}

func TestAppPreviewOfOtherSystem(t *testing.T) {
	other := map[string]string{"darwin": "windows", "windows": "darwin"}[runtime.GOOS]
	if other == "" {
		t.Skip("a setup only moves between macOS and Windows")
	}
	w := newWorld(t)
	b := serverSetup(t)
	b.System = other
	b.Config = "target: sftp://u12345@127.0.0.1:1/backup\nfolders: [{path: ~/Documents}]\n"
	file, password := w.seal(b)
	w.moveTo("bo")
	preview, err := w.app().OpenSetup(t.Context(), file, password)
	wantCode(t, err, "")
	if !preview.Converted || len(preview.Folders) != 1 || preview.Folders[0].Path != filepath.Dir(w.docs) || len(preview.LeftOut) < 4 {
		t.Errorf("%+v", preview)
	}
	if want := "the server 127.0.0.1, with the account u12345"; preview.Target != want {
		t.Errorf("the target is %q, want %q", preview.Target, want)
	}
}
