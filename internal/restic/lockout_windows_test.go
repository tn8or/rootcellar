// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// lockOut makes a file or folder unreadable. An access list would not stop
// restic, which uses its backup privilege when run by an administrator. The
// path is held open without sharing it. On the CI runner restic still saved a file
// held that way, so the content of a file is locked too: then reading fails
// also for a process that could open it.
func lockOut(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// The flag is needed to open a folder.
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	if info.IsDir() {
		if _, err := os.ReadDir(path); err == nil {
			t.Fatalf("%s can still be read", path)
		}
		return
	}
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	if err := windows.LockFileEx(h, flags, 0, ^uint32(0), ^uint32(0), &windows.Overlapped{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err == nil {
		t.Fatalf("%s can still be read", path)
	}
}
