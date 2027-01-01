// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/service"
)

func withoutConsole(*exec.Cmd) {}

func (i *installation) tool(name string, args ...string) string {
	i.t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		i.t.Fatalf("%s %q: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// translocate asks macOS to run an app from a folder that it makes up, as Finder does with
// one that was downloaded and not moved. It prints the path there.
const translocate = `
#include <CoreFoundation/CoreFoundation.h>
#include <dlfcn.h>
#include <stdio.h>
#include <string.h>
int main(int argc, char **argv) {
	void *security = dlopen("/System/Library/Frameworks/Security.framework/Security", RTLD_LAZY);
	CFURLRef (*make)(CFURLRef, CFURLRef, CFErrorRef *) = dlsym(security, "SecTranslocateCreateSecureDirectoryForURL");
	if (!make) { fprintf(stderr, "macOS has no such function\n"); return 1; }
	CFURLRef app = CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)argv[1], strlen(argv[1]), true);
	CFErrorRef error = NULL;
	CFURLRef moved = make(app, NULL, &error);
	char path[4096];
	if (!moved) { if (error) CFShow(error); return 1; }
	if (!CFURLGetFileSystemRepresentation(moved, true, (UInt8 *)path, sizeof path)) return 1;
	puts(path);
	return 0;
}`

// Somebody gets a file, opens the app where it was downloaded, and the window does the rest.
// macOS runs the app from a folder that only can be read then.
func TestServiceAppImport(t *testing.T) {
	i := newInstallation(t)
	data, file, password := i.bo(i.program(i.app))
	downloaded := filepath.Join(i.dir, "Downloads", "Rootcellar.app")
	if err := os.Mkdir(filepath.Dir(downloaded), 0o700); err != nil {
		t.Fatal(err)
	}
	i.tool("/usr/bin/ditto", i.app, downloaded)
	copyTest(t, i.program(downloaded)+"-app")
	i.tool("/usr/bin/codesign", "--force", "--sign", "-", i.program(downloaded)+"-app")
	i.tool("/usr/bin/codesign", "--force", "--sign", "-", downloaded)
	i.tool("/usr/bin/xattr", "-w", "-r", "com.apple.quarantine", "0081;00000000;Test;", downloaded)
	source, mover := filepath.Join(i.dir, "translocate.c"), filepath.Join(i.dir, "translocate")
	i.write(source, translocate)
	i.tool("/usr/bin/clang", "-o", mover, source, "-framework", "CoreFoundation")
	moved := i.tool(mover, downloaded)
	t.Logf("macOS runs it from %s", strings.Replace(moved, i.dir, "", 1))
	if !strings.Contains(moved, "/AppTranslocation/") {
		t.Errorf("macOS runs it from %s", moved)
	}
	// What is not notarized would not start with the mark.
	i.tool("/usr/bin/xattr", "-d", "-r", "com.apple.quarantine", downloaded)

	i.data = data
	run := i.asApp(i.program(moved)+"-app", data, file, password)
	i.wantStarted(run)
	if !strings.Contains(run.Program, "/AppTranslocation/") {
		t.Errorf("it ran as %s", run.Program)
	}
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
