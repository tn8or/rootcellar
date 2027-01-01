// SPDX-License-Identifier: MPL-2.0

//go:build darwin || windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/datadir"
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
		run := useFile(args[0], args[1], string(password))
		if err := json.NewEncoder(os.Stdout).Encode(run); err != nil {
			return 1
		}
		return 0
	}
}

// useFile does what the pages for the first start do.
func useFile(dataDir, file, password string) (run appRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	run.Program, _ = os.Executable()
	a := cli.NewApp(newProgram(), dataDir)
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
	} {
		if step.do(); err != nil {
			run.Failed, run.Error = step.name, cli.Explain(err)
			break
		}
	}
	return run
}

// bo prepares a file with the setup, with the command of program, and returns it with the
// data folder of a person who has none yet.
func (i *installation) bo(program string) (data datadir.Dir, file, password string) {
	i.t.Helper()
	file = filepath.Join(i.dir, "for bo.rootcellar")
	password = filePassword.FindString(i.say(program, 0, []string{"export", file}))
	if password == "" {
		i.t.Fatal("no password is shown")
	}
	return datadir.Dir(filepath.Join(i.dir, "data of bo")), file, password
}

// asApp runs the program, a copy of this test, with the file.
func (i *installation) asApp(program string, data datadir.Dir, file, password string) appRun {
	i.t.Helper()
	ctx, cancel := context.WithTimeout(i.t.Context(), 6*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, appAct, string(data), file)
	withoutConsole(cmd)
	cmd.Stdin = strings.NewReader(password)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	var run appRun
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &run)
	}
	if err != nil {
		i.fatalf("as the app: %v\n%s%s", err, &out, &errOut)
	}
	if strings.Contains(out.String()+errOut.String()+i.log(), password) {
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
