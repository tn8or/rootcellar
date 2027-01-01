// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/tn8or/rootcellar/internal/restic"
)

// hold keeps a file open as a program does that lets nobody else read it.
func hold(t *testing.T, path string) {
	t.Helper()
	h, err := openAlone(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
}

func openAlone(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, err
	}
	// An administrator could still open it, but not read what is locked.
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	if err := windows.LockFileEx(h, flags, 0, ^uint32(0), ^uint32(0), &windows.Overlapped{}); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}

func TestOpenFileIsBackedUp(t *testing.T) {
	if !canSnapshot() {
		if os.Getenv("CI") != "" {
			t.Fatal("the tests must run as an administrator")
		}
		t.Skip("only an administrator can make a shadow copy")
	}
	w := newWorld(t).setUp()
	letter := filepath.Join(w.docs, "letter")
	w.write(letter, "dear me")
	w.write(filepath.Join(w.docs, "other"), "other")
	hold(t, letter)
	w.want(0, words("backup"), "cannot read ")

	was := restic.CanSnapshot
	restic.CanSnapshot = canSnapshot
	defer func() { restic.CanSnapshot = was }()
	if output := w.want(0, words("backup"), "was backed up"); strings.Contains(output, "cannot read") || strings.Contains(output, "shadow copy") {
		t.Errorf("backup said:\n%s", output)
	}
	if output := w.want(0, words("status")); strings.Contains(output, "shadow copy") || strings.Contains(output, "cannot be read") {
		t.Errorf("status said:\n%s", output)
	}
	to := filepath.Join(w.dir, "restored")
	w.want(0, []string{"restore", "latest", letter, "--to", to})
	w.wantFile(filepath.Join(to, "letter"), "dear me")
}
