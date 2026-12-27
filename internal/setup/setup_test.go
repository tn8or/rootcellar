// SPDX-License-Identifier: MPL-2.0

package setup

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/state"
)

// offlineArg makes the test binary act as a restic that has no network.
const offlineArg = "--act-as-offline-restic"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == offlineArg {
		fmt.Fprintln(os.Stderr, "subprocess ssh: ssh: connect to host example.com port 23: Connection refused")
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// memory is a secrets.Store. onSet, if set, is called before each Set.
type memory struct {
	values map[string]string
	onSet  func() error
}

func (m *memory) Get(name string) (string, error) {
	v, ok := m.values[name]
	if !ok {
		return "", secrets.ErrNotFound
	}
	return v, nil
}

func (m *memory) Set(name, value string) error {
	if m.onSet != nil {
		if err := m.onSet(); err != nil {
			return err
		}
	}
	m.values[name] = value
	return nil
}

func (m *memory) Delete(name string) error {
	delete(m.values, name)
	return nil
}

type machine struct {
	*Setup
	secrets *memory
	dir     string // of the repository
}

// newMachine returns a machine that uses the repository in dir.
func newMachine(t *testing.T, dir string) *machine {
	t.Helper()
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("RESTIC_BIN is not set")
		}
		t.Skip("RESTIC_BIN is not set")
	}
	own := t.TempDir()
	statePath := filepath.Join(own, "state.json")
	st, err := state.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	store := &memory{values: map[string]string{}}
	return &machine{secrets: store, dir: dir, Setup: &Setup{
		Repo: func(password string) *restic.Repo {
			return &restic.Repo{
				R:       &restic.Runner{Bin: bin, Repo: dir, Password: password, CacheDir: filepath.Join(own, "cache")},
				Machine: st.MachineID,
			}
		},
		Secrets: store, State: st, StatePath: statePath,
	}}
}

func repoDir(t *testing.T) string { return filepath.Join(t.TempDir(), "repo") }

func (m *machine) goOffline() {
	m.Repo = func(password string) *restic.Repo {
		return &restic.Repo{
			R:       &restic.Runner{Bin: os.Args[0], Password: password, SFTPArgs: []string{offlineArg}},
			Machine: m.State.MachineID,
		}
	}
}

func (m *machine) begin(t *testing.T) string {
	t.Helper()
	code, err := m.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func (m *machine) confirm(t *testing.T, code string) {
	t.Helper()
	if err := m.Confirm(t.Context(), code); err != nil {
		t.Fatal(err)
	}
}

// users returns the labels of the repository's keys, sorted, seen with password.
func (m *machine) users(t *testing.T, password string) []string {
	t.Helper()
	keys, err := m.Repo(password).Keys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var users []string
	for _, k := range keys {
		users = append(users, k.User)
	}
	slices.Sort(users)
	return users
}

func (m *machine) wantOpens(t *testing.T, password string) {
	t.Helper()
	if err := m.Repo(password).Open(t.Context()); err != nil {
		t.Error(err)
	}
}

// wantConfirmed checks the state in memory and on disk.
func (m *machine) wantConfirmed(t *testing.T, want bool) {
	t.Helper()
	saved, err := state.Load(m.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if m.State.RecoveryConfirmed != want || saved.RecoveryConfirmed != want {
		t.Errorf("confirmed: %v in memory and %v on disk, want %v", m.State.RecoveryConfirmed, saved.RecoveryConfirmed, want)
	}
	if want && saved.MachineID != m.State.MachineID {
		t.Error("the machine ID was not saved")
	}
}

func wantKind(t *testing.T, err error, kind restic.Kind) {
	t.Helper()
	var e *restic.Error
	if !errors.As(err, &e) || e.Kind != kind {
		t.Fatalf("error %v, want kind %v", err, kind)
	}
}

// snapshot returns a function that checks that nothing has changed since: not
// the keys of the repository, the secrets or the state.
func (m *machine) snapshot(t *testing.T) (wantUnchanged func()) {
	t.Helper()
	read := func() (files map[string]string, confirmed bool) {
		files = map[string]string{}
		if b, err := os.ReadFile(m.StatePath); err == nil {
			files["state"] = string(b)
		}
		keys, err := os.ReadDir(filepath.Join(m.dir, "keys"))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		for _, k := range keys {
			files["key "+k.Name()] = ""
		}
		for name, v := range m.secrets.values {
			files["secret "+name] = v
		}
		return files, m.State.RecoveryConfirmed
	}
	files, confirmed := read()
	return func() {
		t.Helper()
		nowFiles, nowConfirmed := read()
		if !maps.Equal(files, nowFiles) || confirmed != nowConfirmed {
			t.Errorf("changed from %v, %v to %v, %v", files, confirmed, nowFiles, nowConfirmed)
		}
	}
}

func TestCodeShape(t *testing.T) {
	shape := regexp.MustCompile(`^([A-Z2-7]{4}-){6}[A-Z2-7]{4}$`)
	count := map[rune]int{}
	const codes = 2000
	for range codes {
		code := NewRecoveryCode()
		if !shape.MatchString(code) {
			t.Fatalf("code %q", code)
		}
		for _, c := range strings.ReplaceAll(code, "-", "") {
			count[c]++
		}
	}
	// Each of the 32 characters is expected 1750 times, give or take 42.
	for c, n := range count {
		if n < 1400 || n > 2100 {
			t.Errorf("%c came %d times", c, n)
		}
	}
	if len(count) != 32 {
		t.Errorf("%d different characters, want 32", len(count))
	}
}

func TestNormalizeCode(t *testing.T) {
	const code = "ABCD-EFGH-IJKL-MNOP-QRST-UVWX-YZ23"
	for name, in := range map[string]string{
		"as shown":           code,
		"lower case":         strings.ToLower(code),
		"spaces around":      "  \t" + code + " \r\n",
		"no dashes":          strings.ReplaceAll(code, "-", ""),
		"spaces for dashes":  strings.ReplaceAll(code, "-", " "),
		"line breaks":        "ABCD-EFGH-IJKL-\r\nMNOP-QRST-\nUVWX-YZ23",
		"en dashes":          strings.ReplaceAll(code, "-", "–"),
		"em dashes":          strings.ReplaceAll(code, "-", " — "),
		"hard hyphens":       strings.ReplaceAll(code, "-", "\u2011"),
		"minus signs":        strings.ReplaceAll(code, "-", "\u2212"),
		"soft hyphens":       strings.ReplaceAll(code, "-", "-\u00ad"),
		"no-break spaces":    strings.ReplaceAll(code, "-", "\u00a0"),
		"invisible elements": "\ufeff" + strings.ReplaceAll(code, "-", "-\u200b"),
	} {
		if got := NormalizeCode(in); got != code {
			t.Errorf("%s: %q", name, got)
		}
	}
	for in, want := range map[string]string{
		"":                      "",
		" Some other-password ": "Some other-password",
		code + "A":              code + "A",
		"1BCD" + code[4:]:       "1BCD" + code[4:],
		"ÆBCD" + code[4:]:       "ÆBCD" + code[4:],
	} {
		if got := NormalizeCode(in); got != want {
			t.Errorf("NormalizeCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBeginAndConfirm(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	code := m.begin(t)
	m.wantConfirmed(t, false)
	if NormalizeCode(code) != code {
		t.Errorf("the code %q is not in its own normal form", code)
	}
	daily := m.secrets.values[secrets.RepoKey]
	if len(daily) != 64 {
		t.Errorf("the daily key has %d characters, want 256 bits as hex", len(daily))
	}
	m.wantOpens(t, daily)
	m.wantOpens(t, code)

	m.confirm(t, strings.ToLower(strings.ReplaceAll(code, "-", " ")))
	m.wantConfirmed(t, true)
	if m.secrets.values[secrets.RepoKey] != daily || len(m.secrets.values) != 1 {
		t.Error("the secrets changed")
	}
	b, err := os.ReadFile(m.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), code) || strings.Contains(string(b), daily) {
		t.Error("the state holds a secret")
	}
}

func TestConfirmWrongCode(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	m.begin(t)
	typed := NewRecoveryCode()
	err := m.Confirm(t.Context(), typed)
	wantKind(t, err, restic.WrongPassword)
	if strings.Contains(err.Error(), typed) {
		t.Errorf("the error holds the code: %v", err)
	}
	m.wantConfirmed(t, false)
	if err := m.Confirm(t.Context(), " "); err == nil {
		t.Error("an empty code was accepted")
	}
	m.wantConfirmed(t, false)
}

func TestConfirmDailyKey(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	m.begin(t)
	daily := m.secrets.values[secrets.RepoKey]
	err := m.Confirm(t.Context(), daily)
	wantKind(t, err, restic.WrongPassword)
	if strings.Contains(err.Error(), daily) {
		t.Errorf("the error holds the key: %v", err)
	}
	m.wantConfirmed(t, false)
}

func TestConfirmNotSaved(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	code := m.begin(t)
	m.StatePath = filepath.Join(m.dir, "config", "state.json") // config is a file
	if err := m.Confirm(t.Context(), code); err == nil {
		t.Error("no error")
	}
	if m.State.RecoveryConfirmed {
		t.Error("confirmed, but not saved")
	}
}

func TestBeginTwiceRevokesFirstCode(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	m.confirm(t, first)
	daily := m.secrets.values[secrets.RepoKey]

	second := m.begin(t)
	m.wantConfirmed(t, false)
	wantKind(t, m.Confirm(t.Context(), first), restic.WrongPassword)
	m.wantConfirmed(t, false)
	m.confirm(t, second)
	m.wantConfirmed(t, true)

	if m.secrets.values[secrets.RepoKey] != daily {
		t.Error("the daily key changed")
	}
	if n := len(m.users(t, daily)); n != 2 {
		t.Errorf("%d keys, want the daily key and one code", n)
	}
}

func TestBeginAfterInterruptedInit(t *testing.T) {
	t.Parallel()
	for _, created := range []bool{false, true} {
		m := newMachine(t, repoDir(t))
		daily := newDailyKey()
		m.secrets.values[secrets.RepoKey] = daily
		if created {
			if err := m.Repo(daily).Init(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		m.confirm(t, m.begin(t))
		if m.secrets.values[secrets.RepoKey] != daily {
			t.Error("the daily key was replaced")
		}
		m.wantOpens(t, daily)
	}
}

// The state must be on disk before a key changes, as an interruption can come
// at any time after that.
func TestBeginSavesStateFirst(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	stop := errors.New("stop")
	m.State.RecoveryConfirmed = true
	m.secrets.onSet = func() error {
		m.wantConfirmed(t, false)
		if _, err := os.Stat(m.StatePath); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(m.dir); !os.IsNotExist(err) {
			t.Errorf("the repository was made before the daily key was stored: %v", err)
		}
		return stop
	}
	if _, err := m.Begin(t.Context()); !errors.Is(err, stop) {
		t.Fatalf("error %v, want %v", err, stop)
	}
	m.secrets.onSet = nil

	first := m.begin(t)
	m.confirm(t, first)
	m.StatePath = filepath.Join(m.dir, "config", "state.json") // config is a file
	if _, err := m.Begin(t.Context()); err == nil {
		t.Fatal("no error")
	}
	m.wantOpens(t, first)
}

func TestBeginOnForeignRepository(t *testing.T) {
	t.Parallel()
	owner := newMachine(t, repoDir(t))
	code := owner.begin(t)

	for name, stored := range map[string]map[string]string{
		"no daily key":      {},
		"another daily key": {secrets.RepoKey: newDailyKey()},
	} {
		m := newMachine(t, owner.dir)
		m.secrets.values = stored
		m.State.RecoveryConfirmed = true
		wantUnchanged := m.snapshot(t)
		_, err := m.Begin(t.Context())
		wantKind(t, err, restic.WrongPassword)
		if err == nil || !strings.Contains(err.Error(), "Join") {
			t.Errorf("%s: error %v does not name Join", name, err)
		}
		wantUnchanged()
	}
	owner.confirm(t, code)
}

func TestOffline(t *testing.T) {
	t.Parallel()
	for _, stored := range []map[string]string{{}, {secrets.RepoKey: newDailyKey()}} {
		m := newMachine(t, repoDir(t))
		m.secrets.values = stored
		m.State.RecoveryConfirmed = true
		m.goOffline()
		wantUnchanged := m.snapshot(t)
		_, err := m.Begin(t.Context())
		wantKind(t, err, restic.Offline)
		wantUnchanged()
		wantKind(t, m.Confirm(t.Context(), NewRecoveryCode()), restic.Offline)
		wantUnchanged()
		wantKind(t, m.Join(t.Context(), NewRecoveryCode()), restic.Offline)
		wantUnchanged()
	}
}

func TestSecretsFail(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	code := m.begin(t)
	broken := errors.New("the store is locked")
	m.Secrets = brokenStore{broken}
	wantUnchanged := m.snapshot(t)
	if _, err := m.Begin(t.Context()); !errors.Is(err, broken) {
		t.Errorf("Begin: %v", err)
	}
	if err := m.Join(t.Context(), code); !errors.Is(err, broken) {
		t.Errorf("Join: %v", err)
	}
	wantUnchanged()
}

type brokenStore struct{ err error }

func (b brokenStore) Get(string) (string, error) { return "", b.err }
func (b brokenStore) Set(string, string) error   { return b.err }
func (b brokenStore) Delete(string) error        { return b.err }

func TestJoin(t *testing.T) {
	t.Parallel()
	old := newMachine(t, repoDir(t))
	code := old.begin(t)
	old.confirm(t, code)

	m := newMachine(t, old.dir)
	if err := m.Join(t.Context(), strings.ToLower(code)); err != nil {
		t.Fatal(err)
	}
	m.wantConfirmed(t, true)
	if m.State.MachineID == old.State.MachineID {
		t.Error("two machines have the same ID")
	}
	daily := m.secrets.values[secrets.RepoKey]
	if daily == "" || daily == old.secrets.values[secrets.RepoKey] || daily == code {
		t.Error("the new machine has no daily key of its own")
	}
	m.wantOpens(t, daily)
	old.wantOpens(t, old.secrets.values[secrets.RepoKey])

	// Again: the stored key works, so there is nothing to add.
	users := m.users(t, code)
	m.State.RecoveryConfirmed = false
	if err := m.Join(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	m.wantConfirmed(t, true)
	if m.secrets.values[secrets.RepoKey] != daily {
		t.Error("a working daily key was replaced")
	}
	if got := m.users(t, code); len(users) != 3 || !slices.Equal(got, users) {
		t.Errorf("keys %v, then %v, want the same three", users, got)
	}

	// The new machine can replace the code.
	m.confirm(t, m.begin(t))
}

func TestJoinWrongCode(t *testing.T) {
	t.Parallel()
	owner := newMachine(t, repoDir(t))
	owner.begin(t)
	m := newMachine(t, owner.dir)
	wantUnchanged := m.snapshot(t)
	wantKind(t, m.Join(t.Context(), NewRecoveryCode()), restic.WrongPassword)
	// The old machine's daily key opens the repository, but is not the code.
	wantKind(t, m.Join(t.Context(), owner.secrets.values[secrets.RepoKey]), restic.WrongPassword)
	wantUnchanged()
}

func TestJoinAfterInterruption(t *testing.T) {
	t.Parallel()
	owner := newMachine(t, repoDir(t))
	code := owner.begin(t)
	m := newMachine(t, owner.dir)

	// Stopped when the key was about to be stored: nothing was added.
	stop := errors.New("stop")
	m.secrets.onSet = func() error { return stop }
	wantUnchanged := m.snapshot(t)
	if err := m.Join(t.Context(), code); !errors.Is(err, stop) {
		t.Fatalf("error %v, want %v", err, stop)
	}
	wantUnchanged()
	m.secrets.onSet = nil

	// Stopped after the key was stored, before it was added.
	m.secrets.values[secrets.RepoKey] = newDailyKey()
	if err := m.Join(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	m.wantConfirmed(t, true)
	m.wantOpens(t, m.secrets.values[secrets.RepoKey])
}

// Removing a key locks the repository, so an interrupted Begin can leave a lock.
func TestStaleLock(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	code := m.begin(t)
	daily := m.secrets.values[secrets.RepoKey]
	repo := m.Repo(daily)
	src := t.TempDir()
	noise := make([]byte, 200<<10) // cannot be compressed
	rand.Read(noise)
	if err := os.WriteFile(filepath.Join(src, "file"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Backup(t.Context(), src, nil); err != nil {
		t.Fatal(err)
	}

	// Slowed down, so that it can be killed while it holds an exclusive lock.
	cmd := exec.Command(repo.R.Bin, "check", "--read-data", "--no-cache", "--limit-download=1")
	cmd.Env = append(os.Environ(), "RESTIC_REPOSITORY="+m.dir, "RESTIC_PASSWORD="+daily)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	locks := filepath.Join(m.dir, "locks")
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		// A temporary file has a longer name.
		if names, _ := filepath.Glob(filepath.Join(locks, strings.Repeat("?", 64))); len(names) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("check made no lock")
		}
	}
	// The lock of a running process is respected.
	wantUnchanged := m.snapshot(t)
	_, err := m.Begin(t.Context())
	wantKind(t, err, restic.Locked)
	wantUnchanged()
	cmd.Process.Kill()
	cmd.Wait()

	stale := filepath.Join(t.TempDir(), "locks")
	if err := os.CopyFS(stale, os.DirFS(locks)); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() error{
		"Confirm": func() error { return m.Confirm(t.Context(), code) },
		"Join":    func() error { return m.Join(t.Context(), code) },
	} {
		if err := run(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if err := os.CopyFS(locks, os.DirFS(stale)); err != nil {
			t.Fatal(err)
		}
	}
	m.confirm(t, m.begin(t))
}
