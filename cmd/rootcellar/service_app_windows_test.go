// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
)

// appIn puts this test beside the program rootcellar, as the app is, with the names that they
// have on the page with the downloads. The folder has a name that must be quoted.
func (i *installation) appIn(folder string) (app, program string) {
	i.t.Helper()
	dir := filepath.Join(i.dir, folder)
	app, program = filepath.Join(dir, "rootcellar-app-windows-amd64.exe"), filepath.Join(dir, "rootcellar-windows-amd64.exe")
	if err := exec.Command("cmd", "/c", "mkdir", dir).Run(); err != nil {
		i.t.Fatal(err)
	}
	copyTest(i.t, app)
	if out, err := exec.Command("cmd", "/c", "copy", i.download, program).CombinedOutput(); err != nil {
		i.t.Fatalf("%v: %s", err, out)
	}
	return app, program
}

// asApp runs the program, a copy of this test, with the file.
func (i *installation) asApp(program string, data datadir.Dir, file, password string) appRun {
	i.t.Helper()
	ctx, cancel := context.WithTimeout(i.t.Context(), 6*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, appAct, string(data), file, i.back())
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS} // as the app, which has no console
	cmd.Stdin = strings.NewReader(password)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return i.told(out.String(), errOut.String(), password, err)
}

// Somebody gets a file, and the window does the rest. Here Windows does not ask for an
// administrator, as the one who runs the test is one already.
func TestServiceAppImport(t *testing.T) {
	i := newInstallation(t)
	i.fill()
	app, program := i.appIn("My downloads")
	data, file, password := i.bo(program)
	// The folder for the backups was checked when it was empty, and has files of the preparer now.
	if err := datadir.OnlyAdministrators(i.disk); err != nil {
		t.Fatal(err)
	}
	i.data = data
	run := i.asApp(app, data, file, password)
	i.wantStarted(run)
	i.wantBack(run)
	if n := i.done(); n != 1 {
		t.Errorf("%d backups", n)
	}
	i.wantRunning()
}

// What only an administrator finds out is told in the window.
func TestServiceAppTellsWhyItFailed(t *testing.T) {
	i := newInstallationTo(t, "")
	below := "~/" + filepath.Base(i.dir) // as export refuses a full path in the home folder
	i.configure("target: '" + below + "/backup'\nfolders: [{path: '" + below + "/My docs'}]\nthreads: 1\n")
	app, program := i.appIn("My downloads")
	data, file, password := i.bo(program)
	i.data = data
	run := i.asApp(app, data, file, password)
	if run.Failed != "install" || run.Error.Code != "other" || !strings.Contains(run.Error.Text, filepath.Join(i.disk, "backup")) || !strings.Contains(run.Error.Text, "Nothing was changed") {
		t.Errorf("%s: %+v", run.Failed, run.Error)
	}
	if status, err := service.New().Query(); err != nil || status != (service.Status{}) {
		t.Errorf("it is installed: %+v, %v", status, err)
	}
	if err := datadir.OnlyAdministrators(i.folder); err != nil {
		t.Errorf("others can write what the window shows: %v", err)
	}
}
