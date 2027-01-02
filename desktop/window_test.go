// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// program returns the app that was built, in ROOTCELLAR_WINDOW.
func program(t *testing.T) string {
	app := os.Getenv("ROOTCELLAR_WINDOW")
	if app == "" {
		t.Skip("it opens windows. Set ROOTCELLAR_WINDOW to the app if you want that")
	}
	return app
}

func TestWindowSelfTest(t *testing.T) {
	app := program(t)
	result := filepath.Join(t.TempDir(), "result æ.json")
	begin := time.Now()
	out, err := exec.Command(app, "--self-test", result).CombinedOutput()
	t.Logf("%v\n%s", time.Since(begin).Round(100*time.Millisecond), out)
	b, _ := os.ReadFile(result)
	if want := `{"window":true,"tray":true,"bridge":true}`; err != nil || strings.TrimSpace(string(b)) != want {
		t.Errorf("%v: %s", err, b)
	}
}

// Wails can make the app an updater that replaces any file, with the access to files that the
// person has given to Rootcellar.
func TestWindowIsNoUpdater(t *testing.T) {
	app := program(t)
	dir := t.TempDir()
	// Both can be started, as Wails puts the old one back if the new one cannot.
	target, result := filepath.Join(dir, "target.cmd"), filepath.Join(dir, "result.json")
	const old, replacement = "#!/bin/sh\n", "#!/bin/sh\n\n"
	for path, content := range map[string]string{target: old, filepath.Join(dir, "new"): replacement} {
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("WAILS_UPDATER_HELPER", "1")
	t.Setenv("WAILS_UPDATER_HELPER_TARGET", target)
	t.Setenv("WAILS_UPDATER_HELPER_NEW", filepath.Join(dir, "new"))
	t.Setenv("WAILS_UPDATER_HELPER_LOG", filepath.Join(dir, "log"))
	t.Setenv("WAILS_UPDATER_HELPER_READY", filepath.Join(dir, "ready"))
	out, err := exec.Command(app, "--self-test", result).CombinedOutput()
	b, _ := os.ReadFile(result)
	if want := `{"window":true,"tray":true,"bridge":true}`; err != nil || strings.TrimSpace(string(b)) != want {
		t.Errorf("it did not start as usual: %v: %s\n%s", err, b, out)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != old {
		t.Errorf("the target is now %q, %v", b, err)
	}
	for _, name := range []string{"target.cmd.bak", "log", "ready"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Errorf("it made the file %s", name)
		}
	}
}

func TestWindowSelfTestKeepsFiles(t *testing.T) {
	app := program(t)
	file := filepath.Join(t.TempDir(), "precious")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(app, "--self-test", file).Run(); err == nil {
		t.Error("no error")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "old" {
		t.Errorf("the file is now %q, %v", b, err)
	}
}

// The second one shows the window of the first, and ends.
func TestWindowOnlyOne(t *testing.T) {
	app := program(t)
	first := fromDesktop(exec.Command(app))
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- first.Wait() }()
	defer first.Process.Kill()
	stillOpen := func() {
		t.Helper()
		select {
		case err := <-ended:
			t.Fatalf("the first one ended: %v", err)
		case <-time.After(5 * time.Second):
		}
	}
	stillOpen()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if out, err := fromDesktop(exec.CommandContext(ctx, app)).CombinedOutput(); err != nil {
		t.Errorf("the second one: %v\n%s", err, out)
	}
	stillOpen()
}

// A program for the console is one that shells wait for. The manifest says that Windows opens no
// console for it.
func TestWindowIsForTheConsoleToo(t *testing.T) {
	app := program(t)
	if runtime.GOOS != "windows" {
		t.Skip("only on Windows are both one program")
	}
	f, err := pe.Open(app)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if h := f.OptionalHeader.(*pe.OptionalHeader64); h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
		t.Errorf("the subsystem is %d", h.Subsystem)
	}
	resources := f.Section(".rsrc")
	if resources == nil {
		t.Fatal("it has no icon and version")
	}
	if b, err := resources.Data(); err != nil || !strings.Contains(string(b), ">detached</consoleAllocationPolicy>") {
		t.Errorf("the manifest does not say that it needs no console: %v", err)
	}
}

func TestWindowFitsOnTheScreen(t *testing.T) {
	for name, c := range map[string]struct{ room, want [2]int }{
		"not known":                {[2]int{}, [2]int{920, 800}},
		"a large screen":           {[2]int{3440, 1392}, [2]int{920, 800}},
		"1080 pixels":              {[2]int{1920, 1032}, [2]int{920, 800}},
		"1080 pixels at 125 %":     {[2]int{1536, 816}, [2]int{920, 776}},
		"1080 pixels at 150 %":     {[2]int{1280, 672}, [2]int{920, 632}},
		"a narrow, upright tablet": {[2]int{800, 1232}, [2]int{760, 800}},
	} {
		w, h := fitting(application.Rect{Width: c.room[0], Height: c.room[1]})
		if [2]int{w, h} != c.want {
			t.Errorf("%s: %d x %d, want %v", name, w, h, c.want)
		}
	}
}
