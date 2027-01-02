// SPDX-License-Identifier: MPL-2.0

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/command"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/runlog"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/sshconf"
	"github.com/tn8or/rootcellar/internal/sshtest"
	"github.com/tn8or/rootcellar/internal/state"
)

// programEnv makes the test binary act as the program, with the secrets in the
// folder that it names.
const programEnv = "ROOTCELLAR_TEST_SECRETS"

// lockedEnv makes the test binary act as a restic whose repository is being cleaned
// up, so that nothing may lock it. It names the real one.
const lockedEnv = "ROOTCELLAR_TEST_LOCKED"

// acts are what the test binary does when its first argument is their name, for tests that
// need another person to do it. They return the exit code.
var acts = map[string]func(args []string) int{}

// canSnapshot is the real one. The other tests do without shadow copies, as Windows makes
// only one at a time, and that takes many seconds.
var canSnapshot = restic.CanSnapshot

// slowName is that of a copy of the test binary that acts as a restic that restores slowly,
// so that a test can be sure to see it at work. realEnv names the real one.
const (
	slowName = "slow-restic"
	realEnv  = "ROOTCELLAR_TEST_RESTIC"
)

// runSlowly is the real restic with a limit of 1 MiB a second when it restores. Its data files
// are small, as it reads those that it has begun to the end before it stops. It passes on an
// interrupt. On Windows, that goes to both by itself.
func runSlowly() int {
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	args := append([]string{"--pack-size=4"}, os.Args[1:]...)
	if slices.Contains(args, "restore") && !slices.Contains(args, "--dry-run") {
		args = append([]string{"--limit-download=1024"}, args...)
	}
	cmd := exec.Command(os.Getenv(realEnv), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return 1
	}
	go func() {
		for s := range interrupted {
			cmd.Process.Signal(s)
		}
	}()
	cmd.Wait()
	return cmd.ProcessState.ExitCode()
}

func TestMain(m *testing.M) {
	if strings.HasPrefix(filepath.Base(os.Args[0]), slowName) {
		os.Exit(runSlowly())
	}
	os.Setenv(realEnv, os.Getenv("RESTIC_BIN"))
	restic.CanSnapshot = func() bool { return false }
	if len(os.Args) > 1 && os.Args[1] == sshconf.LinkCommand {
		os.Exit(command.Start(command.New(), os.Args[1:]))
	}
	if len(os.Args) > 1 && acts[os.Args[1]] != nil {
		os.Exit(acts[os.Args[1]](os.Args[2:]))
	}
	if bin := os.Getenv(lockedEnv); bin != "" {
		if !slices.Contains(os.Args, "--no-lock") {
			os.Exit(11)
		}
		cmd := exec.Command(bin, os.Args[1:]...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.Run()
		os.Exit(cmd.ProcessState.ExitCode())
	}
	if dir := os.Getenv(programEnv); dir != "" {
		p := command.New()
		p.Secrets = func(string, bool) secrets.Store { return files(dir) }
		p.Restic = testRestic
		os.Exit(command.Start(p, os.Args[1:]))
	}
	os.Exit(m.Run())
}

func testRestic(context.Context, string) (string, error) { return os.Getenv("RESTIC_BIN"), nil }

// files is a secrets.Store that has nothing to do with this system's.
type files string

func (f files) Get(name string) (string, error) {
	b, err := os.ReadFile(filepath.Join(string(f), name))
	if errors.Is(err, os.ErrNotExist) {
		err = secrets.ErrNotFound
	}
	return string(b), err
}

func (f files) Set(name, value string) error {
	return os.WriteFile(filepath.Join(string(f), name), []byte(value), 0o600)
}

func (f files) Delete(name string) error {
	if err := os.Remove(filepath.Join(string(f), name)); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// world is a computer with one folder, docs, and a person who uses the program.
type world struct {
	t       *testing.T
	dir     string
	data    datadir.Dir
	docs    string
	secrets files
	mail    alert.Mailer
	restic  func(context.Context, string) (string, error)
	photos  func(context.Context, string) (photos.Source, error) // nil where there is no Photos library

	code    string   // the newest recovery code that was shown
	answers []string // given before those that follow from the question

	onAnswer func(question string) // may be nil

	checkTarget func(string) error // for app; nil for the real one
}

func newWorld(t *testing.T) *world {
	t.Helper()
	if os.Getenv("RESTIC_BIN") == "" {
		sshtest.Missing(t, "RESTIC_BIN is not set")
	}
	dir := t.TempDir()
	w := &world{t: t, dir: dir, data: datadir.Dir(filepath.Join(dir, "data")), docs: filepath.Join(dir, "My docs"), secrets: files(t.TempDir()), restic: testRestic}
	for _, d := range []string{w.docs, filepath.Join(dir, "disk")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.configure("target: '" + filepath.Join(dir, "disk", "backup") + "'\nfolders: [{path: '" + w.docs + "'}]\n")
	return w
}

func (w *world) configure(yaml string) {
	w.t.Helper()
	if err := w.data.Create(); err != nil {
		w.t.Fatal(err)
	}
	w.write(w.data.Config(), yaml)
}

func (w *world) write(path, content string) {
	w.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) wantFile(path, want string) {
	w.t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != want {
		w.t.Errorf("%s has %q, %v, want %q", path, b, err, want)
	}
}

func (w *world) state() *state.State {
	w.t.Helper()
	s, err := state.Load(w.data.State())
	if err != nil {
		w.t.Fatal(err)
	}
	return s
}

// terminal is what the person sees and types.
type terminal struct {
	w  *world
	mu sync.Mutex

	shown   bytes.Buffer
	read    int // how much of shown was there at the last answer
	pending []byte
}

var recoveryCode = regexp.MustCompile(`([A-Z2-7]{4}-){6}[A-Z2-7]{4}`)

func (t *terminal) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.shown.Write(b)
}

func (t *terminal) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.shown.String()
}

// Read gives one line, the answer to what was shown since the last.
func (t *terminal) Read(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.pending) == 0 {
		question := t.shown.String()[t.read:]
		t.read = t.shown.Len()
		if code := recoveryCode.FindString(question); code != "" {
			t.w.code = code
		}
		if t.w.onAnswer != nil {
			t.w.onAnswer(question)
		}
		var answer string
		switch {
		case len(t.w.answers) > 0:
			answer, t.w.answers = t.w.answers[0], t.w.answers[1:]
		case strings.Contains(question, "ecovery code"):
			answer = t.w.code
		case strings.Contains(question, "yes"):
			answer = "yes"
		case !strings.Contains(question, "Enter"):
			return 0, io.EOF
		}
		t.pending = []byte(answer + "\n")
	}
	n := copy(b, t.pending)
	t.pending = t.pending[n:]
	return n, nil
}

// run runs the program in this process.
func (w *world) run(ctx context.Context, args ...string) (code int, output string) {
	screen := &terminal{w: w}
	p := cli.Program{In: screen, Out: screen, Err: screen, Version: "test",
		Secrets: func(string, bool) secrets.Store { return w.secrets }, Restic: w.restic, Photos: w.photos,
		Mail:    func(config.Alert, func() (string, error)) alert.Mailer { return w.mail },
		Service: service.None{}}
	code = p.Main(ctx, append([]string{"--data-dir", string(w.data)}, args...))
	return code, screen.String()
}

// want runs the program and compares the exit code and parts of what it says.
func (w *world) want(code int, args []string, texts ...string) string {
	w.t.Helper()
	got, output := w.run(w.t.Context(), args...)
	if got != code {
		w.t.Errorf("%q: exit code %d, want %d", args, got, code)
	}
	for _, text := range texts {
		if !strings.Contains(output, text) {
			w.t.Errorf("%q does not say %q", args, text)
		}
	}
	if w.t.Failed() {
		w.t.Fatalf("%q said:\n%s", args, output)
	}
	return output
}

func words(s string) []string { return strings.Fields(s) }

func (w *world) setUp() *world {
	w.t.Helper()
	w.want(0, words("setup"), "recovery code", "Setup is done")
	return w
}

// inBackground starts the program in a process of its own, which is stopped at the
// end of the test.
func (w *world) inBackground(args ...string) (cmd *exec.Cmd, output *terminal) {
	w.t.Helper()
	cmd = exec.Command(os.Args[0], append([]string{"--data-dir", string(w.data)}, args...)...)
	cmd.Env = append(os.Environ(), programEnv+"="+string(w.secrets))
	output = &terminal{w: w}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	return cmd, output
}

func (w *world) waitFor(output fmt.Stringer, text string) {
	w.t.Helper()
	for begin := time.Now(); !strings.Contains(output.String(), text); time.Sleep(20 * time.Millisecond) {
		if time.Since(begin) > 2*time.Minute {
			w.t.Fatalf("it never said %q:\n%s", text, output)
		}
	}
}

var shortID = regexp.MustCompile(`(?m)^[0-9a-f]{8}\b`)

func TestEndToEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	file := filepath.Join(w.docs, "note [1].txt")
	w.write(file, "the first version")
	setup := w.setUp().want(0, words("setup"), "The configuration is\n\n  "+w.data.Config(), "already set up")
	if recoveryCode.MatchString(setup) {
		t.Error("a second setup shows a code")
	}
	w.want(0, words("status"), w.docs, "never")
	w.want(0, words("backup"), w.docs, "1 new")
	w.write(file, "another version")
	w.want(0, []string{"backup", w.docs}, "1 changed")
	if runs, err := runlog.Load(w.data.History()); err != nil || len(runs) != 2 || runs[0].New != 1 || runs[1].Changed != 1 || runs[1].Snapshot == "" || runs[1].Added == 0 || runs[1].Ended.Before(runs[1].Began) {
		t.Errorf("the history: %+v, %v", runs, err)
	}

	ids := shortID.FindAllString(w.want(0, []string{"snapshots", w.docs}), -1)
	if len(ids) != 2 {
		t.Fatalf("snapshots %q", ids)
	}
	old, newest, all := filepath.Join(w.dir, "old"), filepath.Join(w.dir, "newest"), filepath.Join(w.dir, "all")
	w.want(0, []string{"restore", ids[0], file, "--to", old}, "note [1].txt")
	w.wantFile(filepath.Join(old, "note [1].txt"), "the first version")
	w.want(0, []string{"restore", "--to", newest, "latest", file}, ids[1])
	w.wantFile(filepath.Join(newest, "note [1].txt"), "another version")
	w.want(0, []string{"restore", "latest", w.docs, "--to=" + all})
	w.wantFile(filepath.Join(all, "My docs", "note [1].txt"), "another version")

	// Nothing is restored to a folder with files, so nothing may be said about them.
	for text, args := range map[string][]string{
		"Nothing was changed": {"latest", file},
		"no snapshot":         {"ffffffff", file},
		"not in a folder":     {"latest", filepath.Join(w.dir, "elsewhere")},
	} {
		output := w.want(1, append([]string{"restore", "--to", newest}, args...), text)
		if strings.Contains(output, "cut short") || strings.Contains(output, "Some files are in") {
			t.Errorf("%q said:\n%s", args, output)
		}
	}
	w.want(1, []string{"restore", "latest", file, "--to", newest}, "not empty", "new or empty folder")
	w.wantFile(filepath.Join(newest, "note [1].txt"), "another version")
	w.want(1, []string{"restore", "latest", file + "x", "--to", filepath.Join(w.dir, "none")}, "not in")
	w.want(1, []string{"restore", "ffffffff", file, "--to", filepath.Join(w.dir, "none")}, "ffffffff")
	w.want(1, []string{"snapshots", filepath.Join(w.dir, "other")}, w.docs)
	w.want(0, words("check"), "No damage was found in the 5 percent that was read")
	if output := w.want(0, words("status"), w.docs, "Last backup"); strings.Contains(output, "What to do") {
		t.Errorf("a problem is shown:\n%s", output)
	}

	// The code opens the repository on a computer that replaces this one.
	replacement := *w
	replacement.data, replacement.secrets = datadir.Dir(filepath.Join(w.dir, "data2")), files(t.TempDir())
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	replacement.configure(string(b))
	replacement.want(1, words("setup"), "setup --join")
	output := replacement.want(0, words("setup --join"), "Setup is done", "restore your files first",
		`rootcellar snapshots "`+w.docs+`"`, `rootcellar restore latest "`+w.docs+`" --to `, "rootcellar run --data-dir")
	if strings.Index(output, "rootcellar restore") > strings.Index(output, "rootcellar run --data-dir") {
		t.Errorf("the backups come before the restore:\n%s", output)
	}
	replacement.want(0, []string{"restore", ids[0], file, "--to", filepath.Join(w.dir, "after")})
	w.wantFile(filepath.Join(w.dir, "after", "note [1].txt"), "the first version")
}

// The first backup of a replacement is of a folder that is still empty. It must not be
// taken for the files that were lost.
func TestRestoreAfterReplacement(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	file := filepath.Join(w.docs, "a")
	w.write(file, "a")
	w.setUp().want(0, words("backup"))
	old := w.state().MachineID[:8]
	listed := w.want(0, []string{"snapshots", w.docs})
	if strings.Contains(listed, "omputer") {
		t.Errorf("there is only one computer:\n%s", listed)
	}
	oldID := shortID.FindString(listed)

	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.data, w.secrets = datadir.Dir(filepath.Join(w.dir, "data2")), files(t.TempDir())
	w.configure(string(b))
	w.want(0, words("setup --join"))
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	to := func(name string) string { return filepath.Join(w.dir, name) }
	w.want(0, []string{"restore", "latest", w.docs, "--to", to("before")}, "1 file")
	w.wantFile(filepath.Join(to("before"), "My docs", "a"), "a")

	w.want(0, words("backup"))
	listed = w.want(0, []string{"snapshots", w.docs}, "another computer ("+old+")", "this computer")
	ids := shortID.FindAllString(listed, -1)
	if len(ids) != 2 || ids[0] != oldID {
		t.Fatalf("snapshots %q", ids)
	}
	for _, path := range []string{w.docs, file} {
		w.want(1, []string{"restore", "latest", path, "--to", to("stopped")}, ids[0], ids[1], "this computer", "another computer ("+old+")",
			`rootcellar restore <snapshot> "`+path+`" --to "`+to("stopped")+`"`)
	}
	if _, err := os.Stat(to("stopped")); err == nil {
		t.Error("something was restored")
	}
	w.want(0, []string{"restore", ids[0], w.docs, "--to", to("old")}, "1 file")
	w.wantFile(filepath.Join(to("old"), "My docs", "a"), "a")
	w.want(0, []string{"restore", ids[1], w.docs, "--to", to("new")}, "NO FILES", "empty")

	// Without the state, nobody knows which one this computer is.
	w.write(w.data.State(), "{damaged")
	w.want(1, []string{"restore", "latest", w.docs, "--to", to("stopped")}, ids[0], ids[1], "computer "+old)
	if output := w.want(0, []string{"snapshots", w.docs}, "computer "+old); strings.Contains(output, "this computer") {
		t.Errorf("it guesses:\n%s", output)
	}
}

func TestBackupBeforeSetup(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, command := range []string{"backup", "run", "status", "check", "new-code", "resume-cleanup"} {
		w.want(1, words(command), "rootcellar setup")
	}
	w.data = datadir.Dir(filepath.Join(w.dir, "nothing"))
	for _, command := range []string{"backup", "run", "status", "check", "new-code", "resume-cleanup", "trust-server", "test-mail"} {
		w.want(1, words(command), "rootcellar setup")
	}
	if _, err := os.Stat(string(w.data)); err == nil {
		t.Error("the data folder was made")
	}
}

func TestSecondCopyRefused(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	file := filepath.Join(w.docs, "a")
	w.write(file, "a")
	w.setUp()
	w.mail = mailbox{}
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	cmd, output := w.inBackground("run")
	w.waitFor(output, "backed up")

	if h, ok := w.data.Holder(); !ok || h.Command != "run" {
		t.Errorf("the lock is held by %+v", h)
	}
	for _, command := range []string{"run", "setup", "setup --join", "new-code", "check"} {
		w.want(1, words(command), "running", "stop")
	}
	w.want(0, words("status"), "runs in a window")
	w.want(0, []string{"snapshots", w.docs})
	w.want(0, []string{"restore", "latest", file, "--to", filepath.Join(w.dir, "restored")})
	w.wantFile(filepath.Join(w.dir, "restored", "a"), "a")
	w.configure(string(b) + "alert: {mail_to: me@example.com, smtp_host: mail.example.com}\n")
	w.want(0, words("test-mail"))
	if logs, _ := filepath.Glob(filepath.Join(w.data.SSH(), "ssh*-*")); len(logs) != 0 {
		t.Errorf("logs are left: %q", logs)
	}

	w.configure(string(b))
	w.want(0, words("resume-cleanup"), "not paused")
	w.want(0, words("backup"), "minute")
	if requests, _ := filepath.Glob(filepath.Join(string(w.data), "request-*")); len(requests) != 1 {
		t.Errorf("requests %q", requests)
	}

	if runtime.GOOS == "windows" {
		cmd.Process.Kill() // there is no signal to send
		cmd.Wait()
	} else {
		cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Errorf("after SIGTERM: %v\n%s", err, output)
		}
	}
	w.want(0, words("backup")) // nothing holds the lock now
}

// The program must be able to restore at any time, also during a cleanup of hours.
func TestRestoreDuringCleanup(t *testing.T) {
	w := newWorld(t)
	file := filepath.Join(w.docs, "a")
	w.write(file, "a")
	w.setUp().want(0, words("backup"))
	w.restic = func(context.Context, string) (string, error) { return os.Executable() }
	t.Setenv(lockedEnv, os.Getenv("RESTIC_BIN"))
	w.want(0, []string{"snapshots", w.docs}, "clean")
	w.want(0, []string{"restore", "latest", file, "--to", filepath.Join(w.dir, "restored")}, "clean")
	w.wantFile(filepath.Join(w.dir, "restored", "a"), "a")
}

func TestRunStops(t *testing.T) {
	// Not parallel: "run" sends the log, which all tests share, to its own screen.
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp()
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(2*time.Second, cancel)
	if code, output := w.run(ctx, "run"); code != 0 || !strings.Contains(output, "topped") {
		t.Errorf("exit code %d:\n%s", code, output)
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	other := filepath.Join(w.dir, "other")
	w.configure("target: '" + filepath.Join(w.dir, "disk", "backup") + "'\nfolders: [{path: '" + w.docs + "'}, {path: '" + other + "'}]\n")
	w.write(filepath.Join(w.docs, "a"), "a")
	w.setUp()
	w.want(1, words("backup"), w.docs, "1 new", other, "only tried again", "run")
	w.want(0, words("status"), other, "is missing", "What to do")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	w.want(0, words("backup"))
	if output := w.want(0, words("status")); strings.Contains(output, "is missing") {
		t.Errorf("a solved problem is shown:\n%s", output)
	}

	// Data that is changed at the target.
	packs, _ := filepath.Glob(filepath.Join(w.dir, "disk", "backup", "data", "*", "*"))
	if len(packs) == 0 {
		t.Fatal("no data files")
	}
	good := map[string]string{}
	damage := func() {
		for _, pack := range packs {
			b, err := os.ReadFile(pack)
			if err := errors.Join(err, os.Chmod(pack, 0o600), os.Truncate(pack, 5)); err != nil {
				t.Fatal(err)
			}
			good[pack] = string(b)
		}
	}
	damage()
	if output := w.want(1, words("check"), "pack "+filepath.Base(packs[0]), "resume-cleanup"); strings.Contains(output, "found before") {
		t.Errorf("nothing was wrong before:\n%s", output)
	}
	w.want(0, words("status"), "paused", "damaged")
	w.want(1, words("resume-cleanup"), `"rootcellar check"`, "--anyway")
	if output := w.want(1, words("check"), "reads all data", "can take long"); strings.Index(output, "can take long") > strings.Index(output, "pack ") {
		t.Errorf("it does not say first that it takes long:\n%s", output)
	}
	w.want(1, words("resume-cleanup"), `"rootcellar check"`)
	for pack, content := range good { // someone has repaired it
		w.write(pack, content)
	}
	w.want(0, words("check"), "All data was read", "still paused")
	w.want(0, words("status"), "paused", "resume-cleanup")
	w.want(0, words("resume-cleanup"), "no longer paused")
	if output := w.want(0, words("check"), "5 percent"); strings.Contains(output, "All data") {
		t.Errorf("it did not read all data:\n%s", output)
	}

	damage()
	w.want(1, words("check"))
	w.answers = []string{"no"}
	w.want(1, words("resume-cleanup --anyway"), "nothing was changed")
	w.want(0, words("status"), "paused")
	w.want(0, words("resume-cleanup --anyway"), "no longer paused")
	if output := w.want(0, words("status")); strings.Contains(output, "paused") || strings.Contains(output, "damaged") {
		t.Errorf("a solved problem is shown:\n%s", output)
	}
}

// The data folder is in the backed-up folder, with a name that looks like a pattern.
func TestOwnFilesAreLeftOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.data = datadir.Dir(filepath.Join(w.docs, "own [x] files"))
	w.configure(string(b))
	w.write(filepath.Join(w.docs, "a"), "a")
	if err := os.Mkdir(filepath.Join(w.docs, "own x files"), 0o700); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(w.docs, "own x files", "b"), "b")
	w.setUp()
	w.want(0, words("backup"), "2 new")
	restored := filepath.Join(w.dir, "restored")
	w.want(0, []string{"restore", "latest", w.docs, "--to", restored})
	w.wantFile(filepath.Join(restored, "My docs", "own x files", "b"), "b")
	if _, err := os.Stat(filepath.Join(restored, "My docs", "own [x] files")); err == nil {
		t.Error("the program's own files are in the backup")
	}
}

type mailbox struct{ err error }

func (m mailbox) Send(ctx context.Context, subject, _ string) error {
	if _, limited := ctx.Deadline(); !limited || !strings.Contains(subject, "test") {
		return fmt.Errorf("limited %v, subject %q", limited, subject)
	}
	return m.err
}

func TestTestMail(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.mail = mailbox{}
	w.want(1, words("test-mail"), "mail_to")
	w.configure("target: /x\nfolders: [{path: /y}]\nalert: {mail_to: me@example.com, smtp_host: mail.example.com}\n")
	if runtime.GOOS == "windows" {
		w.configure("target: 'C:\\x'\nfolders: [{path: 'C:\\y'}]\nalert: {mail_to: me@example.com, smtp_host: mail.example.com}\n")
	}
	w.want(0, words("test-mail"), "me@example.com")
	w.mail = mailbox{errors.New("no such server")}
	w.want(1, words("test-mail"), "no such server")
}

// A mail that cannot be sent is only seen by those who look, so they must see it.
func TestMailErrorInStatus(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	w.configure("target: '" + filepath.Join(w.dir, "disk", "backup") + "'\nfolders: [{path: '" + w.docs + "'}, {path: '" + filepath.Join(w.dir, "missing") +
		"'}]\nalert: {mail_to: me@example.com, smtp_host: mail.example.com}\n")
	w.setUp()
	const shown = "could not be sent"
	if output := w.want(0, words("status")); strings.Contains(output, shown) {
		t.Errorf("status said:\n%s", output)
	}
	w.mail = mailbox{errors.New("no such server")} // which also refuses what is not a test
	w.want(1, words("backup"))
	w.want(0, words("status"), shown, "subject", "test-mail", "keeps trying")

	missing := filepath.Join(w.dir, "missing")
	if err := os.Mkdir(missing, 0o700); err != nil {
		t.Fatal(err)
	}
	w.write(filepath.Join(missing, "b"), "b")
	w.want(0, words("backup"))
	if output := w.want(0, words("status"), "The last mail, on ", shown, "subject", "test-mail"); strings.Contains(output, "keeps trying") {
		t.Errorf("no mail is waiting, but status said:\n%s", output)
	}

	w.want(1, words("test-mail"))
	w.want(0, words("status"), shown)
	w.mail = mailbox{}
	// While another copy runs, only that may change the state.
	cfg, err := config.Load(w.data.Config(), w.dir)
	if err != nil {
		t.Fatal(err)
	}
	for asked, version := range []string{"another", cfg.Fingerprint()} { // the first gets no request
		lock, err := w.data.Lock("run")
		if err != nil {
			t.Fatal(err)
		}
		if err := lock.UseConfig(version); err != nil {
			t.Fatal(err)
		}
		w.want(0, words("test-mail"))
		w.want(0, words("status"), shown)
		lock.Unlock()
		if requests, _ := filepath.Glob(filepath.Join(string(w.data), "request-*")); len(requests) != asked {
			t.Errorf("requests %q, want %d", requests, asked)
		}
	}
	w.want(0, words("test-mail"), "was sent")
	if output := w.want(0, words("status")); strings.Contains(output, shown) {
		t.Errorf("status said:\n%s", output)
	}
}

func TestRunDoesRequest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.write(filepath.Join(w.docs, "a"), "a")
	b, err := os.ReadFile(w.data.Config())
	if err != nil {
		t.Fatal(err)
	}
	w.setUp()
	_, output := w.inBackground("run")
	w.waitFor(output, "with 1 folder to back up")
	w.waitFor(output, "backed up: 1 new")
	w.write(filepath.Join(w.docs, "a"), "changed")
	w.want(0, words("backup"), "has been asked")
	w.waitFor(output, "asked to back up")
	w.waitFor(output, "backed up: 0 new and 1 changed")

	// With another configuration, it would not know what is asked for.
	other := filepath.Join(w.dir, "other")
	if err := os.Mkdir(other, 0o700); err != nil {
		t.Fatal(err)
	}
	w.configure("# more\n" + string(b))
	if text := w.want(0, words("status"), "runs in a window"); strings.Contains(text, "older configuration") {
		t.Errorf("a comment matters:\n%s", text)
	}
	w.configure(strings.Replace(string(b), "folders: [", "folders: [{path: '"+other+"'}, ", 1))
	w.want(1, []string{"backup", other}, "older configuration", "restart")
	w.want(1, words("backup"), "older configuration")
	w.want(0, words("status"), "older configuration", "restart")
	if requests, _ := filepath.Glob(filepath.Join(string(w.data), "request-*")); len(requests) != 0 {
		t.Errorf("requests %q", requests)
	}
}

func TestStopDuringBackup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there is no signal to send")
	}
	t.Parallel()
	w := newWorld(t)
	noise := make([]byte, 600<<20)
	rand.Read(noise)
	if err := os.WriteFile(filepath.Join(w.docs, "large"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	noise = nil
	w.setUp()
	cmd, output := w.inBackground("run")
	locks := func() []string {
		names, _ := filepath.Glob(filepath.Join(w.dir, "disk", "backup", "locks", "*"))
		return names
	}
	for begin := time.Now(); len(locks()) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Since(begin) > time.Minute {
			t.Fatalf("no backup began:\n%s", output)
		}
	}
	cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil || !strings.Contains(output.String(), "stopped") {
		t.Errorf("%v\n%s", err, output)
	}
	// restic has removed its lock, so it was waited for.
	if left := locks(); len(left) != 0 {
		t.Errorf("locks are left: %q", left)
	}
	if f := w.state().Folders[w.docs]; !f.LastSuccess.IsZero() || f.Failures.Count != 0 {
		t.Errorf("state %+v", f)
	}
}

func TestPartlyFailedRestore(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	names := []string{"a", "b", "c"}
	for _, name := range names {
		b := make([]byte, 1<<20)
		rand.Read(b)
		w.write(filepath.Join(w.docs, name), string(b))
	}
	w.setUp().want(0, words("backup"))
	// One changed byte in the largest file of data, which is one of the three.
	packs, _ := filepath.Glob(filepath.Join(w.dir, "disk", "backup", "data", "*", "*"))
	largest, content := "", []byte(nil)
	for _, pack := range packs {
		if b, err := os.ReadFile(pack); err == nil && len(b) > len(content) {
			largest, content = pack, b
		}
	}
	content[len(content)/2] ^= 1
	if err := os.Chmod(largest, 0o600); err != nil {
		t.Fatal(err)
	}
	w.write(largest, string(content))

	target := filepath.Join(w.dir, "restored")
	output := w.want(1, []string{"restore", "latest", w.docs, "--to", target}, "new folder", "damaged")
	if strings.Contains(output, "resume-cleanup") {
		t.Errorf("the advice is about the engine:\n%s", output)
	}
	bad := 0
	for _, name := range names {
		want, err := os.ReadFile(filepath.Join(w.docs, name))
		if err != nil {
			t.Fatal(err)
		}
		restored := filepath.Join(target, "My docs", name)
		got, _ := os.ReadFile(restored)
		if ok := bytes.Equal(got, want); ok == strings.Contains(output, restored) {
			t.Errorf("%s is right: %v, which the output does not say:\n%s", name, ok, output)
		} else if !ok {
			bad++
		}
	}
	if bad != 1 {
		t.Errorf("%d files are damaged, want 1", bad)
	}
}

func TestRestoreWithoutState(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	file := filepath.Join(w.docs, "a")
	w.write(file, "a")
	w.setUp().want(0, words("backup"))
	restore := func(to string) []string { return []string{"restore", "latest", file, "--to", filepath.Join(w.dir, to)} }

	w.write(w.data.State(), "{damaged")
	w.want(0, []string{"snapshots", w.docs})
	w.want(0, restore("1"))
	w.wantFile(filepath.Join(w.dir, "1", "a"), "a")
	w.want(1, words("status"), "setup --join", "lost the recovery code", w.data.State())
	if err := os.Remove(w.data.State()); err != nil {
		t.Fatal(err)
	}
	w.want(0, restore("2"))
	first := w.code
	w.want(0, words("setup"), "Setup is done") // the way for those who have lost the code
	if w.code == first {
		t.Error("there is no new code")
	}
	w.want(0, words("backup"))

	w.write(w.data.State(), "{damaged")
	w.secrets = files(t.TempDir())
	w.want(1, restore("3"), "setup --join")
	w.want(1, []string{"snapshots", w.docs}, "setup --join")
	w.want(0, words("setup --join"), "Setup is done")
	// Each lost state gave the computer a new ID, so it looks like several.
	w.want(1, restore("3"), "Nothing was restored", "another computer")
	if _, err := os.Stat(filepath.Join(w.dir, "3")); err == nil {
		t.Error("something was restored")
	}
	byID := restore("3")
	byID[1] = shortID.FindString(w.want(0, []string{"snapshots", w.docs}))
	w.want(0, byID, "1 file")
	w.wantFile(filepath.Join(w.dir, "3", "a"), "a")
	w.want(0, words("backup"))
}

func TestNewerState(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	file := filepath.Join(w.docs, "a")
	w.write(file, "a")
	w.setUp().want(0, words("backup"))
	const newer = `{"Version": 2, "MachineID": "a", "RecoveryConfirmed": true}`
	w.write(w.data.State(), newer)
	for _, command := range []string{"status", "run", "backup", "check", "resume-cleanup", "new-code", "setup", "setup --join"} {
		if output := w.want(1, words(command), "newer version of Rootcellar"); strings.Contains(output, "damaged") {
			t.Errorf("%s says:\n%s", command, output)
		}
	}
	w.wantFile(w.data.State(), newer)
	w.want(0, []string{"snapshots", w.docs})
	w.want(0, []string{"restore", "latest", file, "--to", filepath.Join(w.dir, "restored")})
	w.wantFile(filepath.Join(w.dir, "restored", "a"), "a")
}

// writeRandom makes a file that restic can neither compress nor find again.
func (w *world) writeRandom(path string, bytes int64) {
	w.t.Helper()
	f, err := os.Create(path)
	if err != nil {
		w.t.Fatal(err)
	}
	defer f.Close()
	random := mathrand.NewChaCha8([32]byte([]byte(w.data)[:32]))
	if _, err := io.Copy(bufio.NewWriterSize(f, 1<<20), io.LimitReader(random, bytes)); err != nil {
		w.t.Fatal(err)
	}
}
