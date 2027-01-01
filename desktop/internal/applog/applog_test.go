// SPDX-License-Identifier: MPL-2.0

package applog

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// noTerminal is the standard error of a program that was opened from the desktop.
type noTerminal struct{}

func (noTerminal) Write([]byte) (int, error) { return 0, errors.New("the handle is invalid") }

func TestStart(t *testing.T) {
	was := slog.Default()
	t.Cleanup(func() { slog.SetDefault(was) })
	folder := filepath.Join(t.TempDir(), "own", "app")
	file, err := Start(folder, noTerminal{})
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close() // or Windows does not let the folder be removed
	slog.Info("all is well")
	slog.Error("bridge", "code", "no-such-function")
	slog.Warn("cannot look at the place", "error", errors.New("no such folder"))
	b, err := os.ReadFile(filepath.Join(folder, Name))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(string(b)), "\n"); len(lines) != 2 || !strings.Contains(lines[0], "no-such-function") || !strings.Contains(lines[1], "no such folder") {
		t.Errorf("the log has\n%s", b)
	}
	for range 3000 {
		slog.Warn(strings.Repeat("x", 200))
	}
	files, err := os.ReadDir(folder)
	if err != nil || len(files) != 2 {
		t.Errorf("%v, %v", files, err)
	}
	for _, f := range files {
		if info, err := f.Info(); err != nil || info.Size() > maxSize {
			t.Errorf("%s: %v, %v", f.Name(), info, err)
		}
	}
}
