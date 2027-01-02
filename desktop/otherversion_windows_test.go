// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

// A new version is opened while the old one runs. It asks, and with Yes the old one ends and
// the new one goes on.
func TestWindowQuitsOtherVersion(t *testing.T) {
	app := program(t)
	if os.Getenv("CI") == "" {
		t.Skip("it quits the app of this person, so it is only for CI")
	}
	if findOtherApp() != nil {
		t.Fatal("one runs already")
	}
	b, err := os.ReadFile(app)
	if err != nil {
		t.Fatal(err)
	}
	// The numbers follow the signature and the version of the block VS_FIXEDFILEINFO.
	mark := binary.LittleEndian.AppendUint32(nil, 0xfeef04bd)
	mark = binary.LittleEndian.AppendUint32(mark, 0x00010000)
	if n := bytes.Count(b, mark); n != 1 {
		t.Fatalf("%d blocks with a version", n)
	}
	at := bytes.Index(b, mark) + len(mark)
	binary.LittleEndian.PutUint32(b[at:], 0)
	binary.LittleEndian.PutUint32(b[at+4:], 1<<16)
	old := filepath.Join(t.TempDir(), "old.exe")
	if err := os.WriteFile(old, b, 0o700); err != nil {
		t.Fatal(err)
	}

	start := func(path string) chan error {
		t.Helper()
		cmd := fromDesktop(exec.Command(path))
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait(); close(ended) }()
		t.Cleanup(func() { cmd.Process.Kill(); <-ended })
		return ended
	}
	first := start(old)
	var other *otherApp
	if !soon(func() bool { other = findOtherApp(); return other != nil }) {
		t.Fatal("the old one did not start")
	}
	if other.version != "0.0.1" {
		t.Errorf("found version %q", other.version)
	}
	time.Sleep(5 * time.Second) // as it must have its lock

	second := start(app)
	class, _ := windows.UTF16PtrFromString("#32770") // a message box
	title, _ := windows.UTF16PtrFromString("Rootcellar")
	var box w32.HWND
	if !soon(func() bool { box = w32.FindWindowW(class, title); return box != 0 }) {
		t.Fatal("it did not ask")
	}
	select {
	case err := <-first:
		t.Fatalf("the old one ended before anybody had answered: %v", err)
	case <-time.After(time.Second):
	}
	w32.PostMessage(box, w32.WM_COMMAND, idYes, 0)
	select {
	case <-first:
	case <-time.After(30 * time.Second):
		t.Fatal("the old one did not quit")
	}
	select {
	case err := <-second:
		t.Fatalf("the new one ended too: %v", err)
	case <-time.After(5 * time.Second):
	}
	want, err := fileVersion(app)
	if err != nil {
		t.Fatal(err)
	}
	if now := findOtherApp(); now == nil || now.version != want {
		t.Errorf("after that, %+v runs, want version %s", now, want)
	}
}
