// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
)

func (w *world) disk(name string) string {
	w.t.Helper()
	path := filepath.Join(w.dir, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		w.t.Fatal(err)
	}
	return path
}

// newcomer is a world where nothing is set up, and that may keep its backups anywhere.
func newcomer(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.moveTo("anna")
	w.checkTarget = func(string) error { return nil }
	return w
}

func wantNext(t *testing.T, got cli.NewSetup, err error, next string) {
	t.Helper()
	wantCode(t, err, "")
	if got.Next != next {
		t.Errorf("next is %q, want %q: %+v", got.Next, next, got)
	}
}

// backs up only the documents, as the home folder of a test may hold anything.
func (w *world) onlyDocs(a *cli.App) {
	w.t.Helper()
	settings, err := a.Folders(w.t.Context())
	wantCode(w.t, err, "")
	if len(settings.Folders) != 1 || settings.Folders[0].Path != "~" || settings.Folders[0].Every != "4h" {
		w.t.Errorf("the suggestion is %+v", settings.Folders)
	}
	wantCode(w.t, a.SaveFolders(w.t.Context(), config.Change{Remove: []string{"~"}, Add: []config.NewFolder{{Path: w.docs, Every: "4h"}}}, settings.Version), "")
	if used, err := a.UseSettings(w.t.Context()); err != nil || used != "not-installed" {
		w.t.Errorf("used: %q, %v", used, err)
	}
}

func TestAppNewOnDisk(t *testing.T) {
	w := newcomer(t)
	disk := w.disk("usb")
	a := w.app()
	begun, err := a.BegunSetup(t.Context())
	wantNext(t, begun, err, "place")
	wantGone(t, string(w.data)) // to look changes nothing

	_, err = a.NewCode(t.Context())
	wantCode(t, err, "no-place")
	begun, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: disk})
	wantNext(t, begun, err, "check")
	target := filepath.Join(disk, "Rootcellar")
	if begun.Place != (cli.Place{Kind: "folder", Path: target}) || !strings.Contains(begun.Where, target) {
		t.Errorf("%+v", begun)
	}
	w.onlyDocs(a)
	checked, err := a.CheckPlace(t.Context())
	wantCode(t, err, "")
	if checked.HasBackups {
		t.Error("an empty disk has backups")
	}
	wantGone(t, target)

	first, err := a.NewCode(t.Context())
	wantCode(t, err, "")
	if first.Address != target {
		t.Errorf("the address is %q", first.Address)
	}
	// The app was closed then, so there is a new code, and the old one is no good.
	a = w.app()
	begun, err = a.BegunSetup(t.Context())
	wantNext(t, begun, err, "check")
	checked, err = a.CheckPlace(t.Context())
	wantCode(t, err, "")
	if checked.HasBackups {
		t.Error("its own unfinished setup is called somebody else's")
	}
	if o, err := a.Overview(t.Context()); err != nil || o.Setup != "unfinished" {
		t.Errorf("the state: %+v, %v", o.Setup, err)
	}
	second, err := a.NewCode(t.Context())
	wantCode(t, err, "")
	for _, wrong := range []string{"", "nonsense", first.Code} {
		_, err = a.ConfirmCode(t.Context(), wrong)
		wantCode(t, err, "wrong-code")
	}
	done, err := a.ConfirmCode(t.Context(), " "+strings.ToLower(second.Code)+"\n")
	wantCode(t, err, "")
	if done.Others != nil {
		t.Errorf("others: %+v", done.Others)
	}
	for path, content := range w.contents() {
		if strings.Contains(content, second.Code) {
			t.Errorf("the code is in %s", path)
		}
	}

	// Now it is finished, and nothing here can change it.
	begun, err = a.BegunSetup(t.Context())
	wantNext(t, begun, err, "done")
	_, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: w.disk("other")})
	wantCode(t, err, "running")
	_, err = a.NewCode(t.Context())
	wantCode(t, err, "running")
	_, err = a.ConfirmCode(t.Context(), "") // to see again that it works
	wantCode(t, err, "")
	w.write(filepath.Join(w.docs, "letter"), "dear me")
	w.want(0, words("backup"), "1 new")
}

// A second computer finds the backups of the first, and joins them with their code.
func TestAppNewJoins(t *testing.T) {
	w := newcomer(t)
	disk := w.disk("usb")
	a := w.app()
	begun, err := a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: disk})
	wantNext(t, begun, err, "check")
	w.onlyDocs(a)
	code, err := a.NewCode(t.Context())
	wantCode(t, err, "")
	_, err = a.ConfirmCode(t.Context(), code.Code)
	wantCode(t, err, "")
	w.write(filepath.Join(w.docs, "letter"), "dear me")
	w.want(0, words("backup"), "1 new")
	old := w.docs

	w.moveTo("bo")
	a = w.app()
	// The folder with the backups itself is as good as the one that it is in.
	begun, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: filepath.Join(disk, "Rootcellar")})
	wantNext(t, begun, err, "check")
	if begun.Place.Path != filepath.Join(disk, "Rootcellar") {
		t.Errorf("the place is %q", begun.Place.Path)
	}
	checked, err := a.CheckPlace(t.Context())
	wantCode(t, err, "")
	if !checked.HasBackups {
		t.Error("the backups were not found")
	}
	_, err = a.NewCode(t.Context())
	wantCode(t, err, "has-backups")
	_, err = a.JoinBackups(t.Context(), "nonsense")
	wantCode(t, err, "wrong-code")

	// Another place is fine too, before that.
	begun, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: w.disk("usb2")})
	wantNext(t, begun, err, "check")
	if checked, err := a.CheckPlace(t.Context()); err != nil || checked.HasBackups {
		t.Errorf("the other disk: %+v, %v", checked, err)
	}
	_, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: disk})
	wantCode(t, err, "")

	done, err := a.JoinBackups(t.Context(), code.Code)
	wantCode(t, err, "")
	if done.Others == nil || done.Others.Folder != old {
		t.Errorf("others: %+v", done.Others)
	}
	w.onlyDocs(a)
	w.write(filepath.Join(w.docs, "letter"), "dear you")
	w.want(0, words("backup"), "1 new")
}

func TestAppNewRefusesPlaces(t *testing.T) {
	w := newcomer(t)
	a := w.app()
	for _, p := range []cli.Place{
		{},
		{Kind: "moon"},
		{Kind: "folder"},
		{Kind: "folder", Path: "usb"},
		{Kind: "folder", Path: filepath.Join(w.dir, "gone")},
		{Kind: "server", User: "u"},
		{Kind: "server", Host: "example.com"},
		{Kind: "server", Host: "sftp://example.com", User: "u"},
		{Kind: "server", Host: "example.com:23", User: "u"},
		{Kind: "server", Host: "-oProxyCommand=x", User: "u"},
		{Kind: "server", Host: "example.com", User: "-l x"},
		{Kind: "server", Host: "example.com", User: "u", Port: 70000},
	} {
		_, err := a.SetPlace(t.Context(), p)
		if err == nil {
			t.Errorf("%+v was taken", p)
		}
		wantCode(t, err, "bad-place")
	}
	wantGone(t, w.data.Config())
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: home})
	wantCode(t, err, "bad-place", "another disk")
	wantGone(t, w.data.Config())

	for _, test := range []struct {
		place cli.Place
		want  string
	}{
		{cli.Place{Kind: "server", Host: " u1.your-storagebox.de ", User: "u1"}, "target: 'sftp://u1@u1.your-storagebox.de:23/backup'"},
		{cli.Place{Kind: "server", Host: "example.com", User: "bo", Path: "/srv/it's #1"}, "sftp://bo@example.com:22//srv/it%27s%20%231'"},
		{cli.Place{Kind: "server", Host: "::1", User: "bo", Port: 2222, Path: "a"}, "sftp://bo@[::1]:2222/a"},
	} {
		got, err := a.SetPlace(t.Context(), test.place)
		wantNext(t, got, err, "approve")
		text, err := os.ReadFile(w.data.Config())
		if err != nil || !strings.Contains(string(text), test.want) {
			t.Errorf("%+v gave\n%s", test.place, text)
		}
		if want := strings.TrimSpace(test.place.Path); want != "" && got.Place.Path != want {
			t.Errorf("the path is %q, want %q", got.Place.Path, want)
		}
	}
	_, err = a.CheckPlace(t.Context())
	wantCode(t, err, "not-approved")
}

// On Windows, the service does not use a folder that other programs can change. The person is
// told so at once, and not when the service is installed.
func TestAppNewOnUnsafeFolder(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only on Windows")
	}
	w := newcomer(t)
	w.checkTarget = nil
	_, err := w.app().SetPlace(t.Context(), cli.Place{Kind: "folder", Path: w.disk("usb")})
	if err == nil {
		t.Fatal("a folder that anybody can change was taken")
	}
	wantCode(t, err, "bad-place", "safely")
	wantGone(t, w.data.Config())
}

// The configuration that somebody has begun to write keeps what it has.
func TestAppNewKeepsConfiguration(t *testing.T) {
	w := newcomer(t)
	w.configure("# mine\ntarget: sftp://u@example.com/old # here\nfolders: [{path: '" + w.docs + "'}]\n")
	a := w.app()
	got, err := a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: w.disk("usb")})
	wantNext(t, got, err, "check")
	text, err := os.ReadFile(w.data.Config())
	if err != nil || !strings.Contains(string(text), "# mine") || !strings.Contains(string(text), w.docs) || !strings.Contains(string(text), "# here") || strings.Contains(string(text), "example.com") {
		t.Errorf("%v\n%s", err, text)
	}

	// The example that setup writes has nothing in it that is anybody's.
	w.moveTo("bo")
	w.want(1, words("setup"), "example was written")
	a = w.app()
	got, err = a.BegunSetup(t.Context())
	wantNext(t, got, err, "place")
	got, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: w.disk("usb2")})
	wantNext(t, got, err, "check")
	w.onlyDocs(a)
}

func TestAppNewWithoutDisk(t *testing.T) {
	w := newcomer(t)
	disk := w.disk("usb")
	a := w.app()
	_, err := a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: disk})
	wantCode(t, err, "")
	if err := os.Rename(disk, disk+"2"); err != nil {
		t.Fatal(err)
	}
	_, err = a.CheckPlace(t.Context())
	wantCode(t, err, "not-reachable", "Connect")
	_, err = a.NewCode(t.Context())
	wantCode(t, err, "not-reachable")
	wantGone(t, disk)
	if err := os.Rename(disk+"2", disk); err != nil {
		t.Fatal(err)
	}
	stopped, stop := context.WithCancel(t.Context())
	stop()
	_, err = a.NewCode(stopped)
	wantCode(t, err, "cancelled")
	code, err := a.NewCode(t.Context())
	wantCode(t, err, "")
	_, err = a.ConfirmCode(t.Context(), code.Code)
	wantCode(t, err, "")
}
