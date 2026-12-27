// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

const holdEnv = "ROOTCELLAR_TEST_HOLD"

func TestMain(m *testing.M) {
	if dir := os.Getenv(holdEnv); dir != "" {
		if _, err := Dir(dir).Lock("run"); err != nil {
			os.Exit(1)
		}
		os.Stdout.WriteString("locked\n")
		time.Sleep(time.Minute)
	}
	os.Exit(m.Run())
}

func newDir(t *testing.T) Dir {
	t.Helper()
	d := Dir(filepath.Join(t.TempDir(), "a", "data"))
	if err := d.Create(); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCreate(t *testing.T) {
	d := newDir(t)
	if err := d.Create(); err != nil {
		t.Errorf("again: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	mode := func(path string) os.FileMode {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	if got := mode(string(d)); got != 0o700 {
		t.Errorf("mode %o", got)
	}
	open := Dir(t.TempDir())
	if err := os.Chmod(string(open), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := open.Create(); err != nil || mode(string(open)) != 0o700 {
		t.Errorf("an empty folder: %v, mode %o", err, mode(string(open)))
	}
	if err := errors.Join(os.WriteFile(open.Config(), nil, 0o600), os.Chmod(string(open), 0o770)); err != nil {
		t.Fatal(err)
	}
	if err := open.Create(); err == nil || mode(string(open)) != 0o770 {
		t.Error("a folder with files that others can change was accepted or changed")
	}
}

func TestLock(t *testing.T) {
	d := newDir(t)
	if d.Holder() != "" {
		t.Errorf("held by %q before", d.Holder())
	}
	unlock, err := d.Lock("setup")
	if err != nil {
		t.Fatal(err)
	}
	var held *HeldError
	if _, err := d.Lock("run"); !errors.As(err, &held) || held.Command != "setup" {
		t.Errorf("second lock: %v", err)
	}
	if d.Holder() != "setup" {
		t.Errorf("held by %q", d.Holder())
	}
	unlock()
	if d.Holder() != "" {
		t.Errorf("held by %q after", d.Holder())
	}
	unlock, err = d.Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestLockOfDeadProcess(t *testing.T) {
	d := newDir(t)
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), holdEnv+"="+string(d))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := out.Read(make([]byte, 10)); err != nil {
		t.Fatal(err)
	}
	if d.Holder() != "run" {
		t.Errorf("held by %q", d.Holder())
	}
	cmd.Process.Kill()
	cmd.Wait()
	unlock, err := d.Lock("backup")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestRequests(t *testing.T) {
	d := newDir(t)
	folders := []string{filepath.Join(string(d), "a"), filepath.Join(string(d), "b c")}
	if backups, resume := d.TakeRequests(folders); len(backups) != 0 || resume {
		t.Errorf("got %q, %v from an empty folder", backups, resume)
	}
	if err := errors.Join(d.RequestBackup(folders[1]), d.RequestBackup("/not backed up"), d.RequestResume(),
		os.WriteFile(filepath.Join(string(d), requestPrefix+"rm -rf"), []byte("rm"), 0o600)); err != nil {
		t.Fatal(err)
	}
	backups, resume := d.TakeRequests(folders)
	if !slices.Equal(backups, folders[1:]) || !resume {
		t.Errorf("got %q, %v", backups, resume)
	}
	if left, _ := filepath.Glob(filepath.Join(string(d), requestPrefix+"*")); len(left) != 0 {
		t.Errorf("left: %q", left)
	}
}
