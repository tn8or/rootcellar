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
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/state"
)

// offlineArg makes the test binary act as a restic that has no network.
const offlineArg = "--act-as-offline-restic"

// failArg makes the test binary fail the restic command in the third argument,
// and run the restic in the second for all others.
const failArg = "--fail-command"

func TestMain(m *testing.M) {
	if len(os.Args) > 4 && os.Args[1] == failArg {
		args := os.Args[4:]
		if strings.HasPrefix(strings.Join(args, " "), os.Args[3]) {
			fmt.Fprintln(os.Stderr, "subprocess ssh: client_loop: send disconnect: Connection reset by peer")
			os.Exit(1)
		}
		cmd := exec.Command(os.Args[2], args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.Run()
		os.Exit(cmd.ProcessState.ExitCode())
	}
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

// fail makes a restic command lose the connection, until restore is called.
func (m *machine) fail(command string) (restore func()) {
	real := m.Repo
	m.Repo = func(password string) *restic.Repo {
		r := real(password)
		r.R.SFTPArgs = []string{failArg, r.R.Bin, command}
		r.R.Bin = os.Args[0]
		return r
	}
	return func() { m.Repo = real }
}

// recoveryKeys returns the IDs of the recovery keys in the repository.
func (m *machine) recoveryKeys(t *testing.T) []string {
	t.Helper()
	keys, err := m.Repo(m.secrets.values[secrets.RepoKey]).Keys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, k := range keys {
		if k.User == recoveryUser {
			ids = append(ids, k.ID)
		}
	}
	return ids
}

// wantKeys checks the key IDs in the state in memory and on disk.
func (m *machine) wantKeys(t *testing.T, recovery, pending string) {
	t.Helper()
	saved, err := state.Load(m.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	for where, s := range map[string]*state.State{"memory": m.State, "the file": saved} {
		if s.RecoveryKey != recovery || s.PendingKey != pending {
			t.Errorf("in %s: recovery key %q and pending key %q, want %q and %q", where, s.RecoveryKey, s.PendingKey, recovery, pending)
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
	read := func() map[string]string {
		files := map[string]string{"state in memory": fmt.Sprintf("%+v", *m.State)}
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
		return files
	}
	files := read()
	return func() {
		t.Helper()
		if now := read(); !maps.Equal(files, now) {
			t.Errorf("changed from %v to %v", files, now)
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
	if m.State.RecoveryConfirmed || m.State.RecoveryKey != "" || m.State.PendingKey == "" {
		t.Errorf("state %+v changed, but was not saved", *m.State)
	}
}

// The first code was never confirmed, so nobody relies on it.
func TestBeginTwiceRevokesFirstCode(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	daily := m.secrets.values[secrets.RepoKey]

	second := m.begin(t)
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

func TestReplaceCode(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	m.confirm(t, first)
	firstID := m.recoveryKeys(t)[0]
	m.wantKeys(t, firstID, "")

	// The connection is lost before the new code is in the repository.
	restore := m.fail("key add")
	_, err := m.Begin(t.Context())
	wantKind(t, err, restic.Offline)
	restore()
	m.wantOpens(t, first)
	m.wantConfirmed(t, true)
	m.wantKeys(t, firstID, "")

	// A Begin that is never confirmed changes nothing for the first code, and
	// the next Begin removes the code that it made.
	unused := m.begin(t)
	m.wantOpens(t, first)
	m.wantConfirmed(t, true)
	second := m.begin(t)
	wantKind(t, m.Repo(unused).Open(t.Context()), restic.WrongPassword)
	m.wantOpens(t, first)
	m.wantConfirmed(t, true)
	ids := m.recoveryKeys(t)
	if len(ids) != 2 || !slices.Contains(ids, firstID) {
		t.Fatalf("recovery keys %v, want %s and one more", ids, firstID)
	}
	secondID := ids[0]
	if secondID == firstID {
		secondID = ids[1]
	}
	m.wantKeys(t, firstID, secondID)

	// The first code does not prove that the user has the second.
	wantUnchanged := m.snapshot(t)
	err = m.Confirm(t.Context(), first)
	if err == nil || !strings.Contains(err.Error(), "old") {
		t.Errorf("Confirm with the old code: %v", err)
	}
	if err := m.Confirm(t.Context(), m.secrets.values[secrets.RepoKey]); err == nil {
		t.Error("the daily key was accepted")
	}
	wantUnchanged()

	m.confirm(t, second)
	m.wantConfirmed(t, true)
	m.wantKeys(t, secondID, "")
	wantKind(t, m.Repo(first).Open(t.Context()), restic.WrongPassword)
	m.wantOpens(t, second)
}

func TestRevocationFails(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	m.confirm(t, first)
	for name, finish := range map[string]func(code string) error{
		"Confirm": func(code string) error { return m.Confirm(t.Context(), code) },
		"Begin":   func(string) error { _, err := m.Begin(t.Context()); return err },
	} {
		code := m.begin(t)
		pending := m.State.PendingKey
		restore := m.fail("key remove")
		err := m.Confirm(t.Context(), code)
		restore()
		wantKind(t, err, restic.Offline)
		if !strings.Contains(err.Error(), "not revoked") {
			t.Errorf("error %v does not say that the old code still works", err)
		}
		m.wantConfirmed(t, true)
		m.wantKeys(t, pending, "")
		m.wantOpens(t, first)

		if err := finish(code); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wantKind(t, m.Repo(first).Open(t.Context()), restic.WrongPassword)
		m.wantOpens(t, code)
		first = code
	}
}

// If the state was lost, the machine cannot know that the user has a code that
// works. It must stay until a new one is confirmed.
func TestBeginKeepsUnknownCode(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	m.confirm(t, first)
	m.State.RecoveryKey, m.State.RecoveryConfirmed = "", false

	second := m.begin(t)
	m.wantOpens(t, first)
	m.confirm(t, second)
	wantKind(t, m.Repo(first).Open(t.Context()), restic.WrongPassword)
}

// A state that names a confirmed code that is not in the repository, such as one
// from a restored disk image, does not know which codes the user has.
func TestBeginKeepsPendingCodeWithoutConfirmedOne(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	m.State.RecoveryKey = strings.Repeat("0", 64)
	m.begin(t)
	m.wantOpens(t, first)
}

func TestMissingRepository(t *testing.T) {
	t.Parallel()
	for name, used := range map[string]state.State{
		"confirmed code": {RecoveryKey: "id 1", PendingKey: "id 2", RecoveryConfirmed: true},
		"backup": {
			Folders:    map[string]state.FolderState{"/a": {}, "/b": {LastSuccess: time.Now()}},
			LastForget: time.Now(), LastPrune: time.Now(), LastTrial: time.Now(),
			CleanupPaused: true,
			Problems:      map[string]state.Problem{"trial": {Since: time.Now(), Text: "damaged"}},
		},
	} {
		m := newMachine(t, repoDir(t))
		used.MachineID = m.State.MachineID
		*m.State = used
		wantUnchanged := m.snapshot(t)
		_, err := m.Begin(t.Context())
		wantKind(t, err, restic.NoRepository)
		if !strings.Contains(err.Error(), "disk") {
			t.Errorf("%s: error %v does not say what to do", name, err)
		}
		wantUnchanged()
		if _, err := os.Stat(m.dir); !os.IsNotExist(err) {
			t.Errorf("%s: something was made at the target: %v", name, err)
		}

		m.NewRepository = true
		restore := m.fail("init")
		_, err = m.Begin(t.Context())
		wantKind(t, err, restic.Offline)
		m.wantConfirmed(t, false)
		m.wantKeys(t, "", "")
		// Nothing about the old repository is true for the new one.
		saved, err := state.Load(m.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		empty := &state.State{MachineID: used.MachineID, Folders: map[string]state.FolderState{}, Problems: map[string]state.Problem{}}
		if !reflect.DeepEqual(m.State, empty) || !reflect.DeepEqual(saved, empty) {
			t.Errorf("%s: state %+v, saved as %+v, want only the machine ID", name, m.State, saved)
		}
		restore()
		m.confirm(t, m.begin(t))
		m.wantConfirmed(t, true)
	}
}

func TestNewRepositoryKeepsExisting(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	m.confirm(t, first)
	m.NewRepository = true
	m.begin(t)
	m.wantOpens(t, first)
	m.wantConfirmed(t, true)
}

// A damaged key must not look like a revoked one, but must not stop a new
// machine from getting access either.
func TestDamagedKey(t *testing.T) {
	t.Parallel()
	owner := newMachine(t, repoDir(t))
	code := owner.begin(t)
	m := newMachine(t, owner.dir)

	// restic fails if it reads the damaged key before the one that fits, and the
	// order depends on the file system. Find a name that comes after it.
	for _, digit := range "0123456789abcdef" {
		file := filepath.Join(owner.dir, "keys", strings.Repeat(string(digit), 64))
		if err := os.WriteFile(file, []byte("damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		if m.Repo(code).Open(t.Context()) == nil {
			wantKind(t, owner.Confirm(t.Context(), code), restic.Damaged)
			owner.wantConfirmed(t, false)
			if err := m.Join(t.Context(), code); err != nil {
				t.Fatal(err)
			}
			m.wantConfirmed(t, true)
			return
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	t.Skip("restic always reads the damaged key first")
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

// Interrupted before the daily key is stored, nothing has been made yet.
func TestBeginStoresDailyKeyFirst(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	stop := errors.New("stop")
	m.secrets.onSet = func() error {
		if _, err := os.Stat(m.dir); !os.IsNotExist(err) {
			t.Errorf("the repository was made before the daily key was stored: %v", err)
		}
		return stop
	}
	if _, err := m.Begin(t.Context()); !errors.Is(err, stop) {
		t.Fatalf("error %v, want %v", err, stop)
	}
	m.secrets.onSet = nil
	m.confirm(t, m.begin(t))
}

// If the new key's ID cannot be saved, the old code still works.
func TestBeginNotSaved(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.begin(t)
	m.confirm(t, first)
	path := m.StatePath
	m.StatePath = filepath.Join(m.dir, "config", "state.json") // config is a file
	if _, err := m.Begin(t.Context()); err == nil {
		t.Fatal("no error")
	}
	m.StatePath = path
	m.wantOpens(t, first)
	m.wantConfirmed(t, true)
	m.wantKeys(t, m.State.RecoveryKey, "")

	// The key that was left behind goes with the next Begin.
	m.begin(t)
	if n := len(m.recoveryKeys(t)); n != 2 {
		t.Errorf("%d recovery keys, want the old and the new", n)
	}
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
		if err == nil || !strings.Contains(err.Error(), "rootcellar setup --join") {
			t.Errorf("%s: error %v does not name the command", name, err)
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
	m.wantKeys(t, old.State.RecoveryKey, "")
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

// remember gives the machine a history, as the engine does.
func (m *machine) remember(t *testing.T) {
	t.Helper()
	now := time.Now().Round(0)
	st := m.State
	st.Folders = map[string]state.FolderState{"/a": {LastSuccess: now, LastAttempt: now}}
	st.Problems = map[string]state.Problem{"damage": {Since: now, MailedAt: now}}
	st.Solved = map[string]state.Problem{"target": {Since: now, MailedAt: now}}
	st.LastCheck, st.LastTrial, st.PruneWaitFrom, st.CheckedAll = now, now, now, now
	st.Check.LastSuccess, st.CleanupPaused, st.Reported, st.TargetFull = now, true, []string{"damage"}, []string{"prune"}
	st.MailError = state.MailError{At: now, Text: "no such host"} // has nothing to do with the repository
	if err := st.Save(m.StatePath); err != nil {
		t.Fatal(err)
	}
}

// wantHistory checks that the state has all of what remember made, or none of it, and
// the ID of the repository.
func (m *machine) wantHistory(t *testing.T, want bool) {
	t.Helper()
	saved, err := state.Load(m.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Repo(m.secrets.values[secrets.RepoKey]).ID(t.Context())
	if err != nil || len(id) != 64 {
		t.Fatalf("repository ID %q, %v", id, err)
	}
	for where, s := range map[string]*state.State{"memory": m.State, "the file": saved} {
		if s.RepositoryID != id || s.MachineID == "" || s.MailError.Text == "" {
			t.Errorf("in %s: repository %q, want %q; machine %q, mail error %q", where, s.RepositoryID, id, s.MachineID, s.MailError.Text)
		}
		rest := *s
		rest.MachineID, rest.RepositoryID, rest.RecoveryKey, rest.PendingKey, rest.RecoveryConfirmed, rest.MailError = "", "", "", "", false, state.MailError{}
		empty := reflect.DeepEqual(rest, state.State{Folders: map[string]state.FolderState{}, Problems: map[string]state.Problem{}})
		if empty == want || want && (len(s.Folders) != 1 || !s.CleanupPaused || len(s.Problems) != 1) {
			t.Errorf("in %s: %+v, want the history kept: %v", where, rest, want)
		}
	}
}

// saveSnapshot backs up a file as this machine.
func (m *machine) saveSnapshot(t *testing.T) {
	t.Helper()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Repo(m.secrets.values[secrets.RepoKey]).Backup(t.Context(), src, nil); err != nil {
		t.Fatal(err)
	}
}

// use makes the machine use another repository.
func (m *machine) use(dir string) {
	real := m.Repo
	m.dir = dir
	m.Repo = func(password string) *restic.Repo {
		r := real(password)
		r.R.Repo = dir
		return r
	}
}

// The history is about one repository, and is wrong for any other.
func TestJoinForgetsOtherRepository(t *testing.T) {
	t.Parallel()
	owner := newMachine(t, repoDir(t))
	code := owner.begin(t)
	owner.confirm(t, code)
	m := newMachine(t, repoDir(t))
	m.confirm(t, m.begin(t))
	m.saveSnapshot(t)
	m.remember(t)

	m.use(owner.dir)
	wantUnchanged := m.snapshot(t)
	wantKind(t, m.Join(t.Context(), NewRecoveryCode()), restic.WrongPassword)
	wantUnchanged()
	if err := m.Join(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	m.wantHistory(t, false)
	m.wantConfirmed(t, true)
	m.wantKeys(t, owner.State.RecoveryKey, "")

	m.remember(t)
	if err := m.Join(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	m.wantHistory(t, true)

	// A state from before the ID was kept. Only the snapshots show what it is about.
	m.State.RepositoryID = ""
	m.remember(t)
	if err := m.Join(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	m.wantHistory(t, false)
	m.saveSnapshot(t)
	m.State.RepositoryID = ""
	m.remember(t)
	if err := m.Join(t.Context(), code); err != nil {
		t.Fatal(err)
	}
	m.wantHistory(t, true)
}

// Two disks that are used in turn may have the same daily key.
func TestBeginForgetsOtherRepository(t *testing.T) {
	t.Parallel()
	m := newMachine(t, repoDir(t))
	first := m.dir
	m.confirm(t, m.begin(t))
	m.saveSnapshot(t)
	m.use(repoDir(t))
	m.NewRepository = true
	m.confirm(t, m.begin(t))
	m.remember(t)
	m.NewRepository = false

	m.begin(t) // a new code for the same repository
	m.wantHistory(t, true)
	m.wantConfirmed(t, true)

	m.use(first)
	m.begin(t)
	m.wantHistory(t, false)
	m.wantConfirmed(t, false)

	// Without an ID, the confirmed code shows that it is the same repository, but not
	// that there are backups in it.
	m = newMachine(t, repoDir(t))
	m.confirm(t, m.begin(t))
	m.State.RepositoryID = ""
	m.remember(t)
	m.begin(t)
	m.wantHistory(t, false)
	m.wantConfirmed(t, true)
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

// exists asks the system about a process as restic does before it removes a lock.
func exists(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	defer p.Release()
	return runtime.GOOS == "windows" || p.Signal(syscall.Signal(0)) == nil
}

// skipIfKept skips the test if restic may keep the lock of the killed process:
// the system still knows its ID, because another program holds on to the process
// or a new one has got the ID. restic then keeps the lock for 30 minutes.
func skipIfKept(t *testing.T, err error, pid int) {
	t.Helper()
	if restic.KindOf(err) == restic.Locked && exists(pid) {
		t.Skipf("the system still has a process %d, so restic keeps its lock: %v", pid, err)
	}
}

// untilUnlocked tries again while the lock of a killed process is in the way. Its ID
// can be in use for a moment only: the system may even give it to the restic that is to
// remove the lock, which then finds itself.
func untilUnlocked(run func() error) error {
	err := run()
	for range 4 {
		if restic.KindOf(err) != restic.Locked {
			break
		}
		time.Sleep(time.Second)
		err = run()
	}
	return err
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
	// restic asks the system for the process ID, which stays in use until the
	// parent has let go of the process.
	cmd.Process.Kill()
	_, err = m.Begin(t.Context())
	wantKind(t, err, restic.Locked)
	wantUnchanged()
	cmd.Wait()

	stale := filepath.Join(t.TempDir(), "locks")
	if err := os.CopyFS(stale, os.DirFS(locks)); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func() error{
		"Confirm": func() error { return m.Confirm(t.Context(), code) },
		"Join":    func() error { return m.Join(t.Context(), code) },
	} {
		if err := untilUnlocked(run); err != nil {
			skipIfKept(t, err, cmd.Process.Pid)
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.CopyFS(locks, os.DirFS(stale)); err != nil {
			t.Fatal(err)
		}
	}
	err = untilUnlocked(func() (err error) {
		code, err = m.Begin(t.Context())
		return err
	})
	if err != nil {
		skipIfKept(t, err, cmd.Process.Pid)
		t.Fatal(err)
	}
	m.confirm(t, code)
}
