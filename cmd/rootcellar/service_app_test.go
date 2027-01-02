// SPDX-License-Identifier: MPL-2.0

//go:build darwin || windows

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/command"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
)

// appRun is what the window would have shown, from a copy of this test that is in the place
// of rootcellar-app and uses the setup file like a person.
type appRun struct {
	Program   string // its own path
	Preview   cli.Preview
	Imported  cli.Imported
	Installed cli.Installed
	App       string // where it was installed
	Overview  cli.Overview
	Restored  cli.Restored
	Failed    string // the step
	Error     *cli.AppError
}

const appAct = "act-as-app"

func init() {
	acts[appAct] = func(args []string) int {
		password, err := io.ReadAll(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		run := useFile(args[0], args[1], args[2], string(password))
		if err := json.NewEncoder(os.Stdout).Encode(run); err != nil {
			return 1
		}
		return 0
	}
}

// useFile does what the pages for the first start do, and then those that get files back: all of
// the first folder, in a new folder in the folder back.
func useFile(dataDir, file, back, password string) (run appRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	run.Program, _ = os.Executable()
	a := cli.NewApp(command.New(), dataDir)
	var err error
	for _, step := range []struct {
		name string
		do   func()
	}{
		{"open", func() { run.Preview, err = a.OpenSetup(ctx, file, password) }},
		{"use", func() { run.Imported, err = a.UseSetup(ctx) }},
		{"install", func() { run.Installed, err = a.Install(ctx); run.App = run.Installed.App }},
		{"overview", func() {
			for ; ; time.Sleep(time.Second) {
				if run.Overview, err = a.Overview(ctx); err != nil || run.Overview.Level == "ok" {
					return
				}
			}
		}},
		{"restore", func() { run.Restored, err = getBack(ctx, a, back) }},
	} {
		if step.do(); err != nil {
			run.Failed, run.Error = step.name, cli.Explain(err)
			break
		}
	}
	return run
}

func getBack(ctx context.Context, a *cli.App, parent string) (cli.Restored, error) {
	h, err := a.Snapshots(ctx, "")
	if err != nil {
		return cli.Restored{}, err
	}
	folder := h.Folders[0]
	snapshot := folder.Backups[0].ID
	if _, err := a.List(ctx, snapshot, folder.Path); err != nil {
		return cli.Restored{}, err
	}
	into, err := a.NewPlace(snapshot, parent)
	if err != nil {
		return cli.Restored{}, err
	}
	return a.Restore(ctx, snapshot, folder.Path, into)
}

// fill gives the folder that is backed up more than one small file.
func (i *installation) fill() {
	i.t.Helper()
	deep := filepath.Join(i.docs, "Gær & blåbær [1]", "😀")
	if err := os.MkdirAll(deep, 0o700); err != nil {
		i.t.Fatal(err)
	}
	big := make([]byte, 20<<20) // more than one file of restic
	rand.Read(big)
	i.write(filepath.Join(deep, "big"), string(big))
	i.write(filepath.Join(deep, "nothing"), "")
	i.write(filepath.Join(i.docs, "lines.txt"), "one\r\ntwo\n\x00\xff")
}

// contents has all in a folder by its path there. A folder has a nil.
func contents(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	all := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil || e.IsDir() {
			all[name] = nil
			return err
		}
		b, err := os.ReadFile(path)
		all[name] = append([]byte{}, b...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// wantBack checks that what was restored is the same as what was backed up, byte for byte.
func (i *installation) wantBack(run appRun) {
	i.t.Helper()
	want, got := contents(i.t, i.docs), contents(i.t, filepath.Join(run.Restored.Folder, filepath.Base(i.docs)))
	if len(want) != 7 || run.Restored.Files != 4 || len(run.Restored.Failed) != 0 || filepath.Dir(run.Restored.Folder) != i.back() {
		i.t.Errorf("%d files and folders, and restored %+v", len(want), run.Restored)
	}
	for name, b := range want {
		if is, ok := got[name]; !ok || (is == nil) != (b == nil) || !bytes.Equal(is, b) {
			i.t.Errorf("%q is not the same: %d bytes, want %d", name, len(is), len(b))
		}
		delete(got, name)
	}
	for name := range got {
		i.t.Errorf("%q was not backed up", name)
	}
}

// back is where the files are restored.
func (i *installation) back() string { return filepath.Join(i.dir, "back") }

// bo prepares a file with the setup, and returns it with the data folder of a person who has
// none yet. from is as in say.
func (i *installation) bo(from string) (data datadir.Dir, file, password string) {
	i.t.Helper()
	file = filepath.Join(i.dir, "for bo.rootcellar")
	password = filePassword.FindString(i.say(from, 0, []string{"export", file}))
	if password == "" {
		i.t.Fatal("no password is shown")
	}
	if err := os.Mkdir(i.back(), 0o700); err != nil {
		i.t.Fatal(err)
	}
	return datadir.Dir(filepath.Join(i.dir, "data of bo")), file, password
}

// told reads what useFile has found.
func (i *installation) told(out, errOut, password string, err error) (run appRun) {
	i.t.Helper()
	if err == nil {
		err = json.Unmarshal([]byte(out), &run)
	}
	if err != nil {
		i.fatalf("as the app: %v\n%s%s", err, out, errOut)
	}
	if strings.Contains(out+errOut+i.log(), password) {
		i.t.Error("the password of the file is shown or in the log")
	}
	return run
}

// wantStarted checks that the file led to a backup.
func (i *installation) wantStarted(run appRun) {
	i.t.Helper()
	if run.Failed != "" {
		i.fatalf("%s failed: %+v\n%+v", run.Failed, run.Error, run.Overview)
	}
	if len(run.Preview.Folders) != 1 || run.Preview.Folders[0].Path != i.docs || run.Imported.Others != nil || run.Installed.State != "opened" {
		i.t.Errorf("%+v", run)
	}
	if o := run.Overview; o.Level != "ok" || o.Service != "running" || len(o.Folders) != 1 {
		i.t.Errorf("%+v", o)
	}
}

func copyTest(t *testing.T, to string) {
	t.Helper()
	own, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(own)
	if err == nil {
		os.Remove(to) // or a program that macOS knows already would change
		err = os.WriteFile(to, b, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// wantSameVersion checks that the job tells the same version as what Go has written in its
// program, as the window compares the two.
func wantSameVersion(t *testing.T, data datadir.Dir, program string) {
	t.Helper()
	holder, held := data.Holder()
	if want := service.BuildVersion(program); !held || want != "" && holder.Version != want {
		t.Errorf("the job tells %+v, and %s is the version %q", holder, program, want)
	}
}
