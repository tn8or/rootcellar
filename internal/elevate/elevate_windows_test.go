// SPDX-License-Identifier: MPL-2.0

package elevate

import (
	"context"
	"errors"
	"fmt"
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

// What was allowed is what runs until the end, also if it is read again by its path.
func TestRunKeepsTheProgram(t *testing.T) {
	own, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "app")
	program, moved := filepath.Join(dir, "program.exe"), filepath.Join(filepath.Dir(dir), "moved")
	if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(program, b, 0o700)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ELEVATE_TEST", filepath.Join(t.TempDir(), "arguments"))
	done := make(chan error)
	go func() {
		code, err := run(t.Context(), "open", program, []string{"sleep"})
		if code != 7 {
			err = errors.Join(err, fmt.Errorf("exit code %d", code))
		}
		done <- err
	}()
	time.Sleep(2 * time.Second) // it sleeps for 5
	if err := os.Rename(program, moved); err == nil {
		t.Error("the program was moved while it ran")
	}
	if err := os.Rename(dir, moved); err == nil {
		t.Error("its folder was moved while it ran")
	}
	if _, err := os.ReadFile(program); err != nil {
		t.Errorf("it cannot be read: %v", err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if err := os.Rename(program, moved); err != nil {
		t.Errorf("it is still held after the end: %v", err)
	}
}
