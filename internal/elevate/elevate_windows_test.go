// SPDX-License-Identifier: MPL-2.0

package elevate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The program in this test writes its arguments to a file, or sleeps.
func TestMain(m *testing.M) {
	if file := os.Getenv("ELEVATE_TEST"); file != "" {
		if os.Args[len(os.Args)-1] == "sleep" {
			time.Sleep(5 * time.Second)
		}
		if err := os.WriteFile(file, []byte(strings.Join(os.Args[1:], "\n")), 0o600); err != nil {
			os.Exit(1)
		}
		os.Exit(7)
	}
	os.Exit(m.Run())
}

// "open" is the same without the question, which nobody can answer here.
func TestRun(t *testing.T) {
	own, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "arguments")
	t.Setenv("ELEVATE_TEST", file)
	args := []string{"install", "--data-dir", `C:\A & B\"quoted" %PATH%\`, ""}
	code, err := run(t.Context(), "open", own, args)
	if code != 7 || err != nil {
		t.Errorf("exit code %d, %v", code, err)
	}
	if b, err := os.ReadFile(file); err != nil || !slices.Equal(strings.Split(string(b), "\n"), args) {
		t.Errorf("arguments %q, %v", b, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := run(ctx, "open", own, []string{"sleep"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("it does not end with its context: %v", err)
	}
	if _, err := run(t.Context(), "open", filepath.Join(t.TempDir(), "none.exe"), nil); err == nil {
		t.Error("a program that is not there was started")
	}
	if _, err := Run(t.Context(), "rootcellar.exe", nil); err == nil {
		t.Error("a program without its folder was started")
	}
}
