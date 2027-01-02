// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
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
	if h, ok := d.Holder(); ok {
		t.Errorf("held by %+v before", h)
	}
	lock, err := d.Lock("setup")
	if err != nil {
		t.Fatal(err)
	}
	var held *HeldError
	if _, err := d.Lock("run"); !errors.As(err, &held) || held.Command != "setup" || held.Config != "" {
		t.Errorf("second lock: %v", err)
	}
	config := strings.Repeat("ab", 32)
	if err := lock.UseConfig(config); err != nil {
		t.Fatal(err)
	}
	if h, ok := d.Holder(); !ok || withoutTime(h) != (HeldError{Command: "setup", Config: config}) {
		t.Errorf("held by %+v", h)
	}
	if _, err := d.Lock("run"); !errors.As(err, &held) || held.Config != config {
		t.Errorf("third lock: %v", err)
	}
	lock.Unlock()
	if h, ok := d.Holder(); ok {
		t.Errorf("held by %+v after", h)
	}
	lock, err = d.Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	if h, _ := d.Holder(); withoutTime(h) != (HeldError{Command: "run"}) {
		t.Errorf("an old configuration is left: %+v", h)
	}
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
	if h, _ := d.Holder(); h.Command != "run" {
		t.Errorf("held by %+v", h)
	}
	cmd.Process.Kill()
	cmd.Wait()
	lock, err := d.Lock("backup")
	if err != nil {
		t.Fatal(err)
	}
	lock.Unlock()
}

func TestRequests(t *testing.T) {
	d := newDir(t)
	folders := []string{filepath.Join(string(d), "a"), filepath.Join(string(d), "b c")}
	if got := d.TakeRequests(folders, nil); !reflect.DeepEqual(got, Requests{}) {
		t.Errorf("got %+v from an empty folder", got)
	}
	if err := errors.Join(d.RequestBackup(folders[1]), d.RequestBackup("/not backed up"), d.RequestResume(false),
		os.WriteFile(filepath.Join(string(d), requestPrefix+"rm -rf"), []byte("rm"), 0o600)); err != nil {
		t.Fatal(err)
	}
	got := d.TakeRequests(folders, nil)
	if !slices.Equal(got.Backups, folders[1:]) || !got.Resume || got.ResumeAnyway || len(got.Unknown) != 2 {
		t.Errorf("got %+v", got)
	}
	if err := d.RequestResume(true); err != nil {
		t.Fatal(err)
	}
	if got := d.TakeRequests(folders, nil); got.Resume || !got.ResumeAnyway || got.MailWorks {
		t.Errorf("got %+v", got)
	}
	if err := d.RequestMailWorks(); err != nil {
		t.Fatal(err)
	}
	if got := d.TakeRequests(folders, nil); !got.MailWorks || len(got.Unknown) != 0 {
		t.Errorf("got %+v", got)
	}
	if err := errors.Join(d.RequestForget("/gone"), d.RequestForget("/unknown")); err != nil {
		t.Fatal(err)
	}
	if got := d.TakeRequests(folders, []string{"/gone", folders[0]}); !slices.Equal(got.Forget, []string{"/gone"}) || len(got.Backups) != 0 || len(got.Unknown) != 1 {
		t.Errorf("got %+v", got)
	}
	if left, _ := filepath.Glob(filepath.Join(string(d), requestPrefix+"*")); len(left) != 0 {
		t.Errorf("left: %q", left)
	}
}

func TestLog(t *testing.T) {
	d := Dir("data")
	if got, want := d.Log(), filepath.Join("data", "service.log"); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestHolderTellsAboutTheRepository(t *testing.T) {
	d := Dir(t.TempDir())
	lock, err := d.Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	for _, step := range []struct {
		do   func() error
		want HeldError
	}{
		{func() error { return lock.UseConfig("abc") }, HeldError{Command: "run", Config: "abc"}},
		{func() error { return lock.ReportRepository("offline", true) }, HeldError{Command: "run", Config: "abc", Repository: "offline", NoFullAccess: true}},
		{func() error { return lock.ReportRepository(RepositoryOpened, false) }, HeldError{Command: "run", Config: "abc", Repository: "opened"}},
		{func() error { lock.ReportNoShare(); return lock.ReportRepository(RepositoryOpened, false) }, HeldError{Command: "run", Config: "abc", Repository: "opened", NoShare: true}},
		{func() error { return lock.ReportRepository(RepositoryOpened, true) }, HeldError{Command: "run", Config: "abc", Repository: "opened", NoFullAccess: true, NoShare: true}},
		{func() error { lock.ReportVersion("v0.1"); return lock.UseConfig("def") }, HeldError{Command: "run", Config: "def", Version: "v0.1", Repository: "opened", NoFullAccess: true, NoShare: true}},
	} {
		if err := step.do(); err != nil {
			t.Fatal(err)
		}
		if got, held := d.Holder(); !held || withoutTime(got) != step.want {
			t.Errorf("got %+v, want %+v", got, step.want)
		}
	}
}

func withoutTime(h HeldError) HeldError {
	h.Since = time.Time{}
	return h
}

// The time tells what was done by the copy that runs, and what by one before it.
func TestHolderTellsSinceWhen(t *testing.T) {
	d := Dir(t.TempDir())
	before := time.Now()
	lock, err := d.Lock("run" + Hosted)
	after := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	first, _ := d.Holder()
	if first.Since.Before(before.Round(0)) || first.Since.After(after.Round(0)) {
		t.Errorf("since %v, and not between %v and %v", first.Since, before, after)
	}
	// What it tells later does not change that.
	for _, do := range []func() error{
		func() error { return lock.UseConfig(strings.Repeat("a", 64)) },
		func() error { return lock.ReportMail(true) },
		func() error { lock.ReportNoShare(); return lock.ReportRepository("host-key-changed", true) },
	} {
		if err := do(); err != nil {
			t.Fatal(err)
		}
		if got, _ := d.Holder(); !got.Since.Equal(first.Since) {
			t.Errorf("%+v, want since %v", got, first.Since)
		}
	}
}

func TestHolderTellsAboutTheMail(t *testing.T) {
	d := Dir(t.TempDir())
	lock, err := d.Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	for _, want := range []bool{true, false, true} {
		if err := lock.ReportMail(want); err != nil {
			t.Fatal(err)
		}
		if got, _ := d.Holder(); got.NoMail != want || got.Repository != "" || got.Command != "run" {
			t.Errorf("%+v, want %v", got, want)
		}
	}
}

// A copy from before the time was written may still run when the app is replaced.
func TestHolderWithoutTime(t *testing.T) {
	d := Dir(t.TempDir())
	lock, err := d.Lock("run")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	const old = "run (background)\nabc\noffline\nno-share"
	if err := os.WriteFile(d.path(lockName), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, held := d.Holder(); !held || got != (HeldError{Command: "run", Hosted: true, Config: "abc", Repository: "offline", NoShare: true}) {
		t.Errorf("got %+v", got)
	}
}

// Whether to stop it in a window or with a command depends on who has started it.
func TestHolderTellsWhoStartedIt(t *testing.T) {
	d := Dir(t.TempDir())
	lock, err := d.Lock("run" + Hosted)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Unlock()
	if got, held := d.Holder(); !held || withoutTime(got) != (HeldError{Command: "run", Hosted: true}) {
		t.Errorf("got %+v", got)
	}
	if err := lock.UseConfig("abc"); err != nil {
		t.Fatal(err)
	}
	if got, held := d.Holder(); !held || withoutTime(got) != (HeldError{Command: "run", Hosted: true, Config: "abc"}) {
		t.Errorf("got %+v", got)
	}
}

func TestHomeWithoutFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for name, d := range map[string]Dir{"no file": newDir(t), "no data folder": Dir(filepath.Join(home, "none"))} {
		if got, err := d.Home(); err != nil || got != home {
			t.Errorf("%s: %q, %v, want %q", name, got, err, home)
		}
	}
}

func TestSetHome(t *testing.T) {
	d := newDir(t)
	anna := filepath.Join(t.TempDir(), "Anna Blåbær ")
	if err := d.SetHome(anna); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Home(); err != nil || got != anna {
		t.Errorf("got %q, %v, want %q", got, err, anna)
	}
	if err := d.Create(); err != nil {
		t.Errorf("the data folder is no longer good: %v", err)
	}
	for _, wrong := range []string{"", "anna", "~", anna + "\nx"} {
		if err := d.SetHome(wrong); err == nil {
			t.Errorf("saved %q", wrong)
		}
	}
	if got, err := d.Home(); err != nil || got != anna {
		t.Errorf("a refused one changed it to %q, %v", got, err)
	}
	// A guess would back up the wrong folders.
	for _, damaged := range []string{"", "\n", "anna\n"} {
		if err := os.WriteFile(d.HomeFile(), []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := d.Home(); err == nil || !strings.Contains(err.Error(), d.HomeFile()) {
			t.Errorf("%q gave %q, %v", damaged, got, err)
		}
	}
	// As Notepad saves it.
	if err := os.WriteFile(d.HomeFile(), []byte(anna+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := d.Home(); err != nil || got != anna {
		t.Errorf("got %q, %v, want %q", got, err, anna)
	}
}
