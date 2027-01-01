// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const password = "correct-horse-battery"

func fakeRunner(t *testing.T, mode string) *Runner {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeEnv, mode)
	return &Runner{Bin: bin, Repo: "repo", Password: password, CacheDir: "cache"}
}

func realRunner(t *testing.T) *Runner {
	t.Helper()
	if resticBin == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("RESTIC_BIN is not set")
		}
		t.Skip("RESTIC_BIN is not set")
	}
	dir := t.TempDir()
	return &Runner{Bin: resticBin, Repo: filepath.Join(dir, "repo"), Password: password, CacheDir: filepath.Join(dir, "cache")}
}

func setWaitDelay(t *testing.T, d time.Duration) {
	old := waitDelay
	waitDelay = d
	t.Cleanup(func() { waitDelay = old })
}

func setPipeDelay(t *testing.T, d time.Duration) {
	old := pipeDelay
	pipeDelay = d
	t.Cleanup(func() { pipeDelay = old })
}

func wantError(t *testing.T, err error, kind Kind) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("got %v, want *Error", err)
	}
	if e.Kind != kind {
		t.Errorf("got kind %d (%v), want %d", e.Kind, e, kind)
	}
	return e
}

func TestRunWrongPassword(t *testing.T) {
	r := realRunner(t)
	if err := r.Run(context.Background(), nil, "init", "--json"); err != nil {
		t.Fatal(err)
	}
	r.Password = "wrong"
	e := wantError(t, r.Run(context.Background(), nil, "snapshots", "--json"), WrongPassword)
	if e.ExitCode != 12 {
		t.Errorf("exit code %d, want 12", e.ExitCode)
	}
}

func TestRunNoRepository(t *testing.T) {
	r := realRunner(t)
	e := wantError(t, r.Run(context.Background(), nil, "snapshots", "--json"), NoRepository)
	if e.ExitCode != 10 {
		t.Errorf("exit code %d, want 10", e.ExitCode)
	}
}

func output(t *testing.T, r *Runner, args ...string) []string {
	t.Helper()
	var lines []string
	err := r.Run(context.Background(), func(b []byte) { lines = append(lines, string(b)) }, args...)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestPasswordNotInArgs(t *testing.T) {
	r := fakeRunner(t, "args")
	r.SFTPArgs = []string{"-o", "sftp.args=-F x"}
	var args []string
	for _, l := range output(t, r, "snapshots", "--json") {
		if a, ok := strings.CutPrefix(l, "arg "); ok {
			args = append(args, a)
		}
	}
	if want := []string{"-o", "sftp.args=-F x", "snapshots", "--json"}; !slices.Equal(args, want) {
		t.Errorf("args %q, want %q", args, want)
	}
}

func TestRunEnvironment(t *testing.T) {
	t.Setenv("RESTIC_PASSWORD_FILE", "elsewhere")
	t.Setenv("RESTIC_REPOSITORY", "elsewhere")
	r := fakeRunner(t, "args")
	got := output(t, r)
	slices.Sort(got)
	want := []string{"env RESTIC_CACHE_DIR=cache", "env RESTIC_PASSWORD=" + password, "env RESTIC_REPOSITORY=repo"}
	if !slices.Equal(got, want) {
		t.Errorf("environment %q, want %q", got, want)
	}
}

func TestRunLongAndSlowLines(t *testing.T) {
	r := fakeRunner(t, "lines")
	setPipeDelay(t, 100*time.Millisecond)
	var n int
	err := r.Run(context.Background(), func(b []byte) {
		switch {
		case n == 0:
			if len(b) != 3<<20 {
				t.Errorf("first line has %d bytes", len(b))
			}
			time.Sleep(500 * time.Millisecond) // the process exits meanwhile
		case string(b) != strconv.Itoa(n-1):
			t.Fatalf("line %d is %q", n, b)
		}
		n++
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 5001 {
		t.Errorf("got %d lines, want 5001", n)
	}
}

func TestRunNilOnLine(t *testing.T) {
	if err := fakeRunner(t, "lines").Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}

func TestRunNoPasswordInError(t *testing.T) {
	err := fakeRunner(t, "leak").Run(context.Background(), nil)
	e := wantError(t, err, Unknown)
	if strings.Contains(e.Error(), password) || !strings.Contains(e.Message, "something about") {
		t.Errorf("error %q", e)
	}
}

func TestRunTruncatedStderr(t *testing.T) {
	// The cut goes through a JSON line. Its remainder must not be matched.
	err := fakeRunner(t, "noisy").Run(context.Background(), nil)
	e := wantError(t, err, Unknown)
	if e.Message != "Fatal: something else" {
		t.Errorf("message %q", e.Message)
	}
}

func TestRunFinalMessageOnStdout(t *testing.T) {
	wantError(t, fakeRunner(t, "stdout-exit-error").Run(context.Background(), nil), Damaged)
}

func TestRunMissingBin(t *testing.T) {
	r := &Runner{Bin: filepath.Join(t.TempDir(), "nope")}
	e := wantError(t, r.Run(context.Background(), nil), Unknown)
	if e.Message == "" {
		t.Error("empty message")
	}
}

// cancelOnFirstLine runs the fake, cancels when it prints, and returns the
// first line, the error and the time Run took to return after that.
func cancelOnFirstLine(t *testing.T, r *Runner) (string, error, time.Duration) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var first string
	var cancelled time.Time
	err := r.Run(ctx, func(b []byte) {
		first, cancelled = string(b), time.Now()
		cancel()
	})
	if cancelled.IsZero() {
		t.Fatalf("no output, error %v", err)
	}
	return first, err, time.Since(cancelled)
}

func TestRunCancel(t *testing.T) {
	// An interrupted restic exits by itself; a stubborn one is killed.
	killed := -1
	if runtime.GOOS == "windows" {
		killed = 1
	}
	for mode, code := range map[string]int{"interrupt": 130, "stubborn": killed} {
		t.Run(mode, func(t *testing.T) {
			r := fakeRunner(t, mode)
			setWaitDelay(t, time.Second)
			_, err, took := cancelOnFirstLine(t, r)
			e := wantError(t, err, Interrupted)
			if e.ExitCode != code {
				t.Errorf("exit code %d, want %d", e.ExitCode, code)
			}
			if took > 10*time.Second {
				t.Errorf("took %v", took)
			}
		})
	}
}

// On Windows, a program that has just started can miss an interrupt, so it is killed. A
// little later, it must get one. That counts from when it runs, as a busy computer can take
// long to start it.
func TestRunCancelWhileStarting(t *testing.T) {
	stop := func(after time.Duration, when string, run func(context.Context, context.CancelFunc) error) *Error {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		e := wantError(t, run(ctx, cancel), Interrupted)
		if took := time.Since(start); took > 10*time.Second {
			t.Fatalf("stopped %v after %s, it took %v", after, when, took)
		}
		return e
	}
	for n := range 40 {
		after := time.Duration(n+1) * time.Millisecond
		stop(after, "the start", func(ctx context.Context, cancel context.CancelFunc) error {
			defer time.AfterFunc(after, cancel).Stop()
			return fakeRunner(t, "interrupt").Run(ctx, nil)
		})
	}
	for n := range 20 {
		after := time.Duration(n) * time.Millisecond
		e := stop(after, "its first line", func(ctx context.Context, cancel context.CancelFunc) error {
			return fakeRunner(t, "interrupt").Run(ctx, func([]byte) { time.AfterFunc(after, cancel) })
		})
		if e.ExitCode != 130 {
			t.Errorf("stopped %v after its first line: exit code %d, want 130", after, e.ExitCode)
		}
	}
}

func TestRunCancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	wantError(t, fakeRunner(t, "args").Run(ctx, nil), Interrupted)
}

// killChild stops the fake's child, so that Windows can delete the test binary.
func killChild(t *testing.T, pid string) {
	n, err := strconv.Atoi(pid)
	if err != nil {
		t.Fatalf("child pid %q", pid)
	}
	if p, err := os.FindProcess(n); err == nil {
		p.Kill()
		p.Wait() // fails on Unix, where it is not our child
	}
}

func TestRunCancelWithChildHoldingPipes(t *testing.T) {
	r := fakeRunner(t, "child")
	setPipeDelay(t, 500*time.Millisecond)
	pid, err, took := cancelOnFirstLine(t, r)
	killChild(t, pid)
	wantError(t, err, Interrupted)
	if took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestRunSucceedsWithChildHoldingPipes(t *testing.T) {
	r := fakeRunner(t, "child-exit")
	setPipeDelay(t, 500*time.Millisecond)
	start := time.Now()
	lines := output(t, r)
	if len(lines) != 1 {
		t.Fatalf("lines %q", lines)
	}
	killChild(t, lines[0])
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestTail(t *testing.T) {
	for _, tc := range []struct {
		writes []string
		want   string
	}{
		{[]string{"ab\n", "cd\n"}, "ab\ncd\n"},
		{[]string{"ab\n", "cd\n", "ef\n"}, "cd\nef\n"},
		{[]string{"abcd\nef\n"}, "ef\n"},
		{[]string{"abcdefghij"}, ""},
		{[]string{"abcdefghij", "k\nl\n"}, "l\n"},
	} {
		tail := &tail{limit: 7}
		for _, w := range tc.writes {
			tail.Write([]byte(w))
		}
		if got := tail.String(); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.writes, got, tc.want)
		}
	}
}

// The grace for restic itself must not be spent waiting for its children.
func TestRunCancelDoesNotWaitLongForChild(t *testing.T) {
	r := fakeRunner(t, "child")
	setWaitDelay(t, time.Minute)
	pid, err, took := cancelOnFirstLine(t, r)
	killChild(t, pid)
	wantError(t, err, Interrupted)
	if took > 15*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestRunNoPasswordInSSHLines(t *testing.T) {
	e := wantError(t, fakeRunner(t, "leak-ssh").Run(context.Background(), nil), Unknown)
	if strings.Contains(e.Error(), password) || !strings.Contains(e.Message, "subprocess ssh: saw ***") {
		t.Errorf("error %q", e)
	}
}

func TestRunReadsSSHLog(t *testing.T) {
	const final = "Fatal: unable to start the sftp session"
	run := func(t *testing.T, mode, old string) *Error {
		t.Helper()
		log := filepath.Join(t.TempDir(), "ssh.log")
		if old != "" {
			if err := os.WriteFile(log, []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("ROOTCELLAR_FAKE_LOG", log)
		r := fakeRunner(t, mode)
		r.SSHLog = log
		var e *Error
		if !errors.As(r.Run(t.Context(), nil), &e) {
			t.Fatal("want *Error")
		}
		return e
	}

	e := run(t, "ssh-log", "Host key verification failed.\n")
	if want := final + "\nsubprocess ssh: saw ***\nsubprocess ssh: u@h: Permission denied (publickey)."; e.Kind != AuthRejected || e.Message != want {
		t.Errorf("got kind %d, message %q", e.Kind, e.Message)
	}
	// ssh did not write this time, so an old message must not count.
	if e := run(t, "no-session", "Host key verification failed.\n"); e.Kind != Unknown || e.Message != final {
		t.Errorf("old log: got kind %d, message %q", e.Kind, e.Message)
	}
	if e := run(t, "no-session", ""); e.Kind != Unknown || e.Message != final {
		t.Errorf("no log: got kind %d, message %q", e.Kind, e.Message)
	}
	// Only the end is read, like stderr.
	if e := run(t, "ssh-log-long", ""); e.Kind != Unknown || len(e.Message) > len(final)+1100 || !strings.Contains(e.Message, "Load key") {
		t.Errorf("long log: got kind %d, %d bytes", e.Kind, len(e.Message))
	}
}

func TestRunPassesJSONFromStderr(t *testing.T) {
	var out, errs int
	for _, l := range output(t, fakeRunner(t, "both")) {
		switch {
		case l == fmt.Sprintf(`{"out":%d}`, out):
			out++
		case l == fmt.Sprintf(`{"message_type":"error","n":%d}`, errs):
			errs++
		default:
			t.Fatalf("unexpected line %q", l)
		}
	}
	if out != 2000 || errs != 2000 {
		t.Errorf("got %d stdout and %d stderr lines, want 2000 of each", out, errs)
	}
}

func TestRunBackupUnreadableFile(t *testing.T) {
	r := realRunner(t)
	src := t.TempDir()
	file := filepath.Join(src, "connection lost.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	lockOut(t, file)
	if err := r.Run(context.Background(), nil, "init", "--json"); err != nil {
		t.Fatal(err)
	}
	var reported bool
	err := r.Run(context.Background(), func(b []byte) {
		s := string(b)
		reported = reported || strings.Contains(s, `"message_type":"error"`) && strings.Contains(s, "connection lost.txt")
	}, "backup", "--json", src)
	e := wantError(t, err, Unknown)
	if e.ExitCode != 3 || !reported {
		t.Errorf("exit code %d, file reported: %v", e.ExitCode, reported)
	}
}

func TestRunRestoreMissingPath(t *testing.T) {
	r := realRunner(t)
	ctx := context.Background()
	src := t.TempDir()
	for _, args := range [][]string{{"init", "--json"}, {"backup", "--json", src}} {
		if err := r.Run(ctx, nil, args...); err != nil {
			t.Fatal(err)
		}
	}
	wantError(t, r.Run(ctx, nil, "restore", "latest:/Connection lost", "--target", t.TempDir(), "--json"), Unknown)
}

func TestThreads(t *testing.T) {
	for repo, option := range map[string]string{"/disk/repo": "local.connections=3", "sftp:u@h:repo": "sftp.connections=5"} {
		r := fakeRunner(t, "args")
		r.Repo, r.Threads, r.Connections = repo, 3, 5
		if got := output(t, r, "snapshots"); !strings.Contains(strings.Join(got, "\n"), option) {
			t.Errorf("%s: %q, without %s", repo, got, option)
		}
		if env := r.env(); !slices.Contains(env, "RESTIC_READ_CONCURRENCY=3") {
			t.Errorf("%s: no RESTIC_READ_CONCURRENCY", repo)
		}
	}
}

// restic must know the options.
func TestThreadsWithRestic(t *testing.T) {
	r := newRepo(t)
	r.R.Threads = 3
	src := t.TempDir()
	write(t, src, "a")
	backup(t, r, src)
}
