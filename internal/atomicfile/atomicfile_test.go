// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new folder", "file")
	for _, content := range []string{"a long first version", "second"} {
		if err := Write(path, []byte(content), nil); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil || string(b) != content {
			t.Errorf("read %q, %v, want %q", b, err, content)
		}
	}
	if info, err := os.Stat(path); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode())
	}
	wantOnlyFile(t, path)
}

func TestWriteFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := Write(path, []byte("old"), nil); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("refused")
	err := Write(path, []byte("new"), func(tmp string) error {
		// Nothing may be in the file before others are kept out.
		if b, err := os.ReadFile(tmp); err != nil || len(b) != 0 {
			t.Errorf("read %q, %v from the file before it was restricted", b, err)
		}
		return refused
	})
	if !errors.Is(err, refused) {
		t.Errorf("error %v, want %v", err, refused)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "old" {
		t.Errorf("read %q, %v, want the old content", b, err)
	}
	wantOnlyFile(t, path)
}

func wantOnlyFile(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("the folder holds %v, %v, want only the file", entries, err)
	}
}

// Windows refuses to replace a file that somebody reads at that moment. The app reads the
// files of the service all the time, and must not keep it from saving.
func TestReadWhileItIsWritten(t *testing.T) {
	logTries(t)
	path := filepath.Join(t.TempDir(), "file")
	if err := Write(path, []byte("content"), nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				if b, err := Read(path); err != nil || string(b) != "content" {
					t.Errorf("read %q, %v", b, err)
					return
				}
			}
		})
	}
	for range 200 {
		if err := Write(path, []byte("content"), nil); err != nil {
			t.Error(err)
			break
		}
	}
	close(done)
	readers.Wait()
}
