// SPDX-License-Identifier: MPL-2.0

package logfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogIsReplacedWhenFull(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	const max = 100
	var written strings.Builder
	// Opened twice, as the size of what is there counts after a restart too.
	n := 0
	for range 2 {
		w, err := Open(path, max)
		if err != nil {
			t.Fatal(err)
		}
		for range 7 {
			n++
			line := fmt.Sprintf("line %02d ........................\n", n) // 33 bytes, so 3 in each file
			written.WriteString(line)
			if _, err := w.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
			now := read(t, path)
			if len(now) > max || len(read(t, path+".old")) > max {
				t.Fatalf("after line %d a file is over %d bytes", n, max)
			}
			// No line is lost at the change: the two files are the end of what was written.
			if all := read(t, path+".old") + now; !strings.HasSuffix(written.String(), all) || !strings.HasSuffix(now, line) || n > 3 && len(all) < max {
				t.Fatalf("after line %d the files hold %q", n, all)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 2 {
		t.Errorf("%d files, %v", len(entries), err)
	}
}

// A file that cannot be renamed goes on, and is replaced when it can be.
func TestLogThatCannotBeRenamed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	inTheWay := filepath.Join(path+".old", "file")
	if err := os.MkdirAll(inTheWay, 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	write := func(line string) {
		t.Helper()
		if n, err := w.Write([]byte(line)); n != len(line) || err != nil {
			t.Fatalf("wrote %d, %v", n, err)
		}
	}
	for _, line := range []string{"first\n", "second\n", "third\n"} {
		write(line)
	}
	if got := read(t, path); got != "first\nsecond\nthird\n" {
		t.Errorf("holds %q", got)
	}
	if err := os.RemoveAll(path + ".old"); err != nil {
		t.Fatal(err)
	}
	write("fourth\n")
	if old, now := read(t, path+".old"), read(t, path); old != "first\nsecond\nthird\n" || now != "fourth\n" {
		t.Errorf("holds %q and %q", old, now)
	}
}

func TestLongLineIsCut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	w, err := Open(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if n, err := w.Write([]byte("0123456789abc\n")); n != 14 || err != nil {
		t.Errorf("wrote %d, %v", n, err)
	}
	if got := read(t, path); got != "0123456789" {
		t.Errorf("holds %q", got)
	}
}

func TestOpenAFolder(t *testing.T) {
	if _, err := Open(t.TempDir(), 100); err == nil {
		t.Error("a folder is opened as a log")
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}
