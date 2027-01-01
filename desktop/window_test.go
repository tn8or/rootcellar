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
	// It must not become the updater of Wails, which ends at once.
	t.Setenv("WAILS_UPDATER_HELPER_MODE", "1")
	result := filepath.Join(t.TempDir(), "result æ.json")
	begin := time.Now()
	out, err := exec.Command(app, "--self-test", result).CombinedOutput()
	t.Logf("%v\n%s", time.Since(begin).Round(100*time.Millisecond), out)
	b, _ := os.ReadFile(result)
	if want := `{"window":true,"tray":true,"bridge":true}`; err != nil || strings.TrimSpace(string(b)) != want {
		t.Errorf("%v: %s", err, b)
	}
}

// The second one shows the window of the first, and ends.
func TestWindowOnlyOne(t *testing.T) {
	app := program(t)
	first := exec.Command(app)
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
	if out, err := exec.CommandContext(ctx, app).CombinedOutput(); err != nil {
		t.Errorf("the second one: %v\n%s", err, out)
	}
	stillOpen()
}

func TestWindowHasNoConsole(t *testing.T) {
	app := program(t)
	if runtime.GOOS != "windows" {
		t.Skip("only Windows opens one")
	}
	f, err := pe.Open(app)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if h := f.OptionalHeader.(*pe.OptionalHeader64); h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Errorf("the subsystem is %d", h.Subsystem)
	}
	if f.Section(".rsrc") == nil {
		t.Error("it has no icon and version")
	}
}
