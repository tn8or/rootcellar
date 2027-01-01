// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The other app opens when this program has ended, and not before, with its window or hidden.
func TestWindowStartsAnotherApp(t *testing.T) {
	const appEnv, hiddenEnv = "ROOTCELLAR_TEST_NEXT", "ROOTCELLAR_TEST_HIDDEN"
	if app := os.Getenv(appEnv); app != "" { // as the app that is about to end
		args := []string{}
		if os.Getenv(hiddenEnv) != "" {
			args = []string{"-g", "--args", "--hidden"}
		}
		if !startAfterThis(app, args...) {
			t.Error("not started")
		}
		time.Sleep(2 * time.Second)
		if _, err := os.Stat(filepath.Join(filepath.Dir(app), "began")); err == nil {
			t.Error("it began before this one had ended")
		}
		return
	}
	program(t)
	for _, hidden := range []string{"", "1"} {
		dir := t.TempDir()
		app, began := filepath.Join(dir, "Next & new.app"), filepath.Join(dir, "began")
		programs := filepath.Join(app, "Contents", "MacOS")
		if err := os.MkdirAll(programs, 0o700); err != nil {
			t.Fatal(err)
		}
		for path, text := range map[string]string{
			filepath.Join(programs, "next"): "#!/bin/sh\necho \"arguments: $*\" > '" + began + "'\n",
			filepath.Join(app, "Contents", "Info.plist"): `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleExecutable</key><string>next</string><key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleIdentifier</key><string>com.example.next` + hidden + `</string></dict></plist>`,
		} {
			if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv(appEnv, app)
		t.Setenv(hiddenEnv, hidden)
		if out, err := exec.Command(os.Args[0], "-test.run", "^TestWindowStartsAnotherApp$", "-test.v").CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		want := "arguments:"
		if hidden != "" {
			want += " --hidden"
		}
		got := ""
		for begin := time.Now(); got == "" && time.Since(begin) < 20*time.Second; time.Sleep(200 * time.Millisecond) {
			b, _ := os.ReadFile(began)
			got = strings.TrimSpace(string(b))
		}
		if got != want {
			t.Errorf("hidden %q: it began with %q, want %q", hidden, got, want)
		}
		t.Setenv(appEnv, "")
	}
}
