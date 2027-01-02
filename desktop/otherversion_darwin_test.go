// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A new version is opened from another folder while the old one runs, as after a download.
// macOS starts it too, and it asks. What the button does is then done here, as nobody can
// press it.
func TestWindowQuitsOtherVersion(t *testing.T) {
	app := filepath.Dir(filepath.Dir(filepath.Dir(program(t))))
	if os.Getenv("CI") == "" {
		t.Skip("it quits the app of this person, so it is only for CI")
	}
	run := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	if pid, path, _ := runningApp(bundleID); pid != 0 {
		t.Fatalf("%s runs already", path)
	}
	old := filepath.Join(t.TempDir(), "old", "Rootcellar.app")
	run("/bin/mkdir", "-p", filepath.Dir(old))
	run("/usr/bin/ditto", app, old)
	run("/usr/bin/plutil", "-replace", "CFBundleShortVersionString", "-string", "0.0.1", filepath.Join(old, "Contents", "Info.plist"))
	run("/usr/bin/codesign", "--force", "--sign", "-", old)

	run("/usr/bin/open", old)
	var pid int
	var path string
	var other *otherApp
	if !soon(func() bool { pid, path, other = runningApp(bundleID); return pid != 0 }) {
		t.Fatal("the old one did not start")
	}
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
	if !sameFile(path, old) || other.version != "0.0.1" {
		t.Errorf("found version %q at %s", other.version, path)
	}
	time.Sleep(5 * time.Second) // as it must have its lock

	began := time.Now()
	second := exec.Command("/usr/bin/open", "-W", app)
	if err := second.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- second.Wait() }()
	select { // without the question, it gives way at once
	case err := <-ended:
		t.Fatalf("the new one ended after %v: %v", time.Since(began), err)
	case <-time.After(10 * time.Second):
	}
	if gone(pid) {
		t.Fatal("the old one ended before anybody had answered")
	}
	if !other.quit(30 * time.Second) {
		t.Fatal("the old one did not quit")
	}
	newPID, path, _ := runningApp(bundleID)
	if newPID == 0 || !sameFile(path, app) {
		t.Errorf("after that, %d runs, at %q", newPID, path)
	}
	if newPID != 0 {
		syscall.Kill(newPID, syscall.SIGKILL)
	}
}

func sameFile(a, b string) bool {
	first, err := os.Stat(a)
	if err != nil {
		return false
	}
	second, err := os.Stat(b)
	return err == nil && os.SameFile(first, second)
}
