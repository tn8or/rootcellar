// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
)

func (i *installation) tool(name string, args ...string) string {
	i.t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		i.t.Fatalf("%s %q: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// openedAsApp is asApp for a whole app that is opened as Finder does it.
func (i *installation) openedAsApp(app string, data datadir.Dir, file, password string) appRun {
	i.t.Helper()
	ctx, cancel := context.WithTimeout(i.t.Context(), 6*time.Minute)
	defer cancel()
	in, out, errOut := filepath.Join(i.dir, "in"), filepath.Join(i.dir, "out"), filepath.Join(i.dir, "errors")
	i.write(in, password)
	i.write(out, "")
	i.write(errOut, "")
	said, err := exec.CommandContext(ctx, "/usr/bin/open", "-W", "-n", "--stdin", in, "--stdout", out, "--stderr", errOut,
		app, "--args", appAct, string(data), file, i.back()).CombinedOutput()
	wrote, _ := os.ReadFile(out)
	complained, _ := os.ReadFile(errOut)
	return i.told(string(wrote), string(said)+string(complained), password, err)
}

// Somebody gets a file, opens the app where it was downloaded, and the window does the rest.
// macOS runs the app from a folder that only can be read then.
func TestServiceAppImport(t *testing.T) {
	i := newInstallation(t)
	i.fill()
	data, file, password := i.bo(i.app)
	downloaded := filepath.Join(i.dir, "Downloads", "Rootcellar.app")
	if err := os.Mkdir(filepath.Dir(downloaded), 0o700); err != nil {
		t.Fatal(err)
	}
	i.tool("/usr/bin/ditto", i.app, downloaded)
	copyTest(t, i.program(downloaded)+"-app")
	i.tool("/usr/bin/codesign", "--force", "--sign", "-", i.program(downloaded)+"-app")
	i.tool("/usr/bin/codesign", "--force", "--sign", "-", downloaded)
	// As downloaded with a browser, and allowed by the person to be opened.
	i.tool("/usr/bin/xattr", "-w", "-r", "com.apple.quarantine", "00c1;00000000;Test;", downloaded)

	i.data = data
	run := i.openedAsApp(downloaded, data, file, password)
	t.Logf("macOS ran it from %s", run.Program)
	if !strings.Contains(run.Program, "/AppTranslocation/") {
		t.Errorf("it ran as %s", run.Program)
	}
	i.wantStarted(run)
	i.wantBack(run)
	status, err := service.New().Query()
	if err != nil || run.App != status.App || !strings.HasSuffix(run.App, "Applications/Rootcellar.app") {
		t.Errorf("installed %q, and the job is %+v, %v", run.App, status, err)
	}
	i.installed = run.App
	i.wantRunning()
	if out, err := exec.Command("/usr/bin/xattr", "-r", i.installed).CombinedOutput(); strings.Contains(string(out), "quarantine") {
		t.Errorf("the copy is marked as downloaded, so it would not run from there: %s, %v", out, err)
	}
	i.tool("/usr/bin/codesign", "--verify", "--strict", "--deep", i.installed)
}
