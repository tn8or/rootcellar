# Backup Engine Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A command line program that sets up, runs, cleans, checks and restores encrypted backups on macOS and Windows, and sends mail when something needs action.

**Architecture:** One Go binary, `rootcellar`. `internal/engine` decides what is due and runs one restic process at a time through `internal/restic`, which turns restic's output into typed results. Setup, state, secrets and mail are separate packages, so the later Wails app can use the engine unchanged.

**Tech Stack:** Go 1.27, restic 0.19.1, `go.yaml.in/yaml/v3`, `golang.org/x/crypto/ssh`, `golang.org/x/sys/windows`, GitHub Actions.

**Spec:** [docs/design.md](../../design.md), with test results in [docs/restic-behaviour.md](../../restic-behaviour.md)

**Later stages, each with its own plan:** 2. Wails app, tray icon, local socket and exclude preview. 3. LaunchAgent, Windows service with VSS, and installers. 4. The separate check for dead machines.

## Global Constraints

- Module path `github.com/tn8or/rootcellar`. License MPL 2.0; every Go file starts with `// SPDX-License-Identifier: MPL-2.0`.
- restic is pinned to 0.19.1 and verified by SHA-256. Never use a restic found on `PATH`, except in tests through `RESTIC_BIN`.
- Every restic call uses `--json` where supported and passes the repository password in the environment, never as an argument.
- No secret is written to logs, state, config or error text.
- One restic process at a time per machine.
- No backup runs before the recovery code is confirmed. The code is never stored.
- Code, comments and messages are in English.
- CI runs `go vet ./...` and `go test ./...` on `ubuntu-latest`, `macos-latest` and `windows-latest`. SFTP tests need `sshd` and run on Linux only; tests with a local target run everywhere.

## Review Focus

1. **The folder exists but cannot be opened** (macOS without Full Disk Access): restic saves an empty snapshot. Expected: a failed backup, not a success. Test in Task 2.
2. **Paths with spaces, commas or apostrophes**, such as `Application Support`: Expected: SFTP works. Test in Task 3.
3. **The machine is renamed:** Expected: old and new snapshots stay in one retention group. Test in Task 4.
4. **The clock moves backwards** after a run: Expected: the folder is due, not blocked until the old time returns. Test in Task 6.
5. **Setup is interrupted** after the repository is created: Expected: running it again finishes, and no unconfirmed recovery code still works. Test in Task 5.

## File Structure

| File | Responsibility |
| --- | --- |
| `cmd/rootcellar/main.go` | Command line, wiring, exit codes |
| `internal/config/config.go` | Parse and validate the YAML file |
| `internal/restic/runner.go`, `errors.go` | Run restic, parse JSON, classify failures |
| `internal/restic/repo.go` | Backup, retention, check, keys, restore |
| `internal/sshconf/sshconf.go` | Key pair, pinned host key, `ssh_config` |
| `internal/secrets/` | Keychain, DPAPI, and a file store for tests |
| `internal/setup/setup.go` | First setup, recovery code, new machine |
| `internal/state/state.go` | Last runs, open problems, confirmation |
| `internal/alert/alert.go`, `mail.go` | When to write, and SMTP |
| `internal/engine/engine.go` | What is due, in which order |
| `internal/bundle/bundle.go` | Download and verify restic |

---

### Task 1: Project and config

**Files:** Create `go.mod`, `.github/workflows/ci.yml`, `internal/config/config.go`; test `internal/config/config_test.go`

**Interfaces — Produces:**

```go
type Config struct {
    Target    Target
    Exclude   []string
    Retention Retention     // KeepAllDays, KeepMonthly int
    Folders   []Folder      // Path string; Every time.Duration; Exclude []string
    Alert     Alert         // NoSuccessFor time.Duration; MailTo, MailFrom, SMTPHost, SMTPUser string; SMTPPort int
}
type Target struct{ User, Host string; Port int; Path string } // Host == "" means a local or network path
func Load(path string) (*Config, error)
func Parse(b []byte, home string) (*Config, error)
func (c *Config) ExcludesFor(f Folder) []string // global first, then local, no duplicates
```

Durations accept Go syntax and whole days (`90d`). `~/` expands to `home`. Defaults: `keep_all: 90d`, `keep_monthly: 12`, `every: 24h`, `no_success_for: 3d`, SFTP port 22.

- [ ] **Step 1: Write failing tests**
  - `TestParseDesignExample`: the YAML in the spec gives port 23, user and host as written, path `backup` (relative to the login folder), 90 days, 12 months, 4h and 24h, and 3 days.
  - `TestExcludesFor`: Pictures gives `[node_modules .DS_Store *.tmp *.lrdata]`.
  - `TestParseRejects`, one case each, with the field name in the error: no target, no folders, `every: 0h`, `keep_all: 0d`, the same folder twice, a relative folder path, an unknown key, a password inside the target URL.
  - `TestParseUNCTarget`: `\\server\share\backup` gives an empty `Host` and that path.
- [ ] **Step 2:** Run `go test ./internal/config` and see it fail to compile.
- [ ] **Step 3:** Implement. Decode with `KnownFields(true)`.
- [ ] **Step 4:** Run `go test ./internal/config`. Expected: `ok`.
- [ ] **Step 5:** Add CI with the matrix from Global Constraints, and commit: `add config parsing and CI`.

### Task 2: Run restic and classify failures

**Files:** Create `internal/restic/runner.go`, `errors.go`; test `errors_test.go`, `runner_test.go`, `testmain_test.go`

**Interfaces — Produces:**

```go
type Kind int // Unknown, Offline, AuthRejected, HostKeyChanged, TargetFull, WrongPassword,
              // NoRepository, Locked, SourceMissing, SourceUnreadable, Damaged, Interrupted
type Error struct{ Kind Kind; ExitCode int; Message string }
func (e *Error) Error() string
func KindOf(err error) Kind
func Classify(exitCode int, stdout, stderr string) *Error // nil for exit code 0

type Runner struct{ Bin, Repo, Password, CacheDir string; SFTPArgs []string }
func (r *Runner) Run(ctx context.Context, onLine func([]byte), args ...string) error
```

Rules, first match wins: codes 10, 11, 12 and 130 map directly; then stderr and the final message, ignoring case:

| Text | Kind |
| --- | --- |
| `host key verification failed` | HostKeyChanged |
| `permission denied (` | AuthRejected |
| `no space left on device`, `quota exceeded` | TargetFull |
| `connection refused`, `could not resolve hostname`, `timed out`, `no route to host`, `network is unreachable`, `connection lost`, `connection reset` | Offline |
| `all source directories/files do not exist` | SourceMissing |
| `repository contains errors`, `ciphertext verification failed` | Damaged |

Everything else is Unknown. Exit code 3 is handled by `Backup` in Task 4. Cancelling `ctx` sends an interrupt and kills the process after 30 seconds; on Windows, where an interrupt cannot be sent, it kills at once.

- [ ] **Step 1: Write failing tests**
  - `TestClassify`: one case per row in the first table of `docs/restic-behaviour.md`, using the quoted text.
  - `TestClassifyFilePermissionIsNotAuth`: `open /x: permission denied` is not AuthRejected.
  - `TestRunWrongPassword` and `TestRunNoRepository` against a real restic and a temporary folder.
  - `TestPasswordNotInArgs`: a fake `Bin` prints its arguments; the password is not among them.
  - `TestMain` uses `RESTIC_BIN`, and skips integration tests when it is empty unless `CI` is set, where it fails.
- [ ] **Step 2:** Run `go test ./internal/restic` and see it fail.
- [ ] **Step 3:** Implement. Set `RESTIC_REPOSITORY`, `RESTIC_PASSWORD` and `RESTIC_CACHE_DIR`; remove every other `RESTIC_*` variable from the inherited environment. `SFTPArgs` is empty for local targets. Keep only the last 64 KB of stderr.
- [ ] **Step 4:** Download restic 0.19.1 in CI, set `RESTIC_BIN`, run the tests. Expected: `ok`.
- [ ] **Step 5:** Commit: `run restic and classify its failures`.

### Task 3: SSH setup

**Files:** Create `internal/sshconf/sshconf.go`; test `sshconf_test.go`, `sftp_linux_test.go`

**Interfaces — Produces:**

```go
type Files struct{ Dir string } // id_ed25519, known_hosts, ssh_config
func (f Files) EnsureKey() (publicKey string, err error)   // keeps an existing key
func FetchHostKey(ctx context.Context, host string, port int) (key ssh.PublicKey, fingerprint string, err error)
func (f Files) Pin(host string, port int, key ssh.PublicKey) error
func (f Files) WriteConfig(t config.Target) error
func (f Files) ResticArgs() []string // two items: "-o" and the CSV-encoded sftp.args option
func RepoURL(t config.Target) string // "sftp:rootcellar:<path>", or the plain path for a local target
```

`ssh_config` has one host, `rootcellar`, with `HostName`, `Port`, `User`, quoted `IdentityFile` and `UserKnownHostsFile`, `IdentitiesOnly yes`, `StrictHostKeyChecking yes`, `BatchMode yes`, `ConnectTimeout 30`, `ServerAliveInterval 30` and `ServerAliveCountMax 4`.

`ResticArgs` CSV-encodes `sftp.args=-F "<path>"` with `encoding/csv`, because restic parses `-o` as CSV before splitting it.

- [ ] **Step 1: Write failing tests**
  - `TestEnsureKeyKeepsExisting`: two calls return the same key. On macOS and Linux the file mode is `0600`.
  - `TestSFTPWithAwkwardPath` (Linux): with files in a folder called `O'Neil, App Support`, `restic init` works against a local `sshd` on a free port.
  - `TestChangedHostKey` (Linux): pinning another key gives `HostKeyChanged`.
  - `TestRejectedKey` (Linux): an unauthorised key gives `AuthRejected`.
  - `TestStoppedServer` (Linux): gives `Offline`.
- [ ] **Step 2:** Run `go test ./internal/sshconf` and see it fail.
- [ ] **Step 3:** Implement. On Windows, set an access list on the key file for the current user and `SYSTEM` only, as Windows' `ssh` refuses a key others can read.
- [ ] **Step 4:** Run the tests on all three systems. Expected: `ok`.
- [ ] **Step 5:** Commit: `set up SSH key, pinned host key and config`.

### Task 4: Repository operations

**Files:** Create `internal/restic/repo.go`; test `repo_test.go`

**Interfaces — Consumes:** `Runner`, `Error`, `Kind`. **Produces:**

```go
type Repo struct{ R *Runner; Machine string } // Machine is a fixed ID, passed as --host
type FileError struct{ Path, Message string }
type BackupResult struct{ SnapshotID string; FilesNew, FilesChanged int; BytesAdded int64; Unreadable []FileError }
type Snapshot struct{ ID string; Time time.Time; Paths []string }
type Key struct{ ID, User string; Current bool }
type Node struct{ Path, Type string; Size int64; ModTime time.Time }

func (r *Repo) Init(ctx context.Context) error
func (r *Repo) Open(ctx context.Context) error // cat config
func (r *Repo) Backup(ctx context.Context, folder string, excludes []string) (BackupResult, error)
func (r *Repo) Snapshots(ctx context.Context, folder string) ([]Snapshot, error) // "" means all; oldest first
func (r *Repo) Forget(ctx context.Context, keepAllDays, keepMonthly int) error
func (r *Repo) Prune(ctx context.Context) error
func (r *Repo) Check(ctx context.Context, readPercent int) error
func (r *Repo) AddKey(ctx context.Context, user, password string) error
func (r *Repo) Keys(ctx context.Context) ([]Key, error)
func (r *Repo) RemoveKey(ctx context.Context, id string) error
func (r *Repo) List(ctx context.Context, snapshotID string) ([]Node, error)
func (r *Repo) Restore(ctx context.Context, snapshotID, path, targetDir string) error
```

- `Forget` runs `--group-by host,paths --keep-within <A>d --keep-monthly <M + ceil(A/30) + 2>`, as 90 days can touch 5 calendar months. Changed in review: `--keep-within-monthly` would delete all older history after a long pause.
- `Forget` and `Prune` on `Locked`: run `restic unlock` once and try once more. It only removes stale locks.
- `Backup` on exit code 3 returns the result with `Unreadable` filled from `during == "archival"` lines and a nil error. If one of those paths is `folder` itself, it returns `SourceUnreadable`.
- `Backup` returns `SourceMissing` without starting restic when the folder does not exist.
- `AddKey` passes the new password on stdin, so it is never in a file or an argument.
- `Restore` uses `--verify` and refuses a `targetDir` that exists and is not empty.

- [ ] **Step 1: Write failing tests**, all against a local repository
  - `TestBackupAndRestore`: a file with spaces and `æøå` in its name comes back with the same bytes.
  - `TestExcludes`: `node_modules` and `*.tmp` are not in `List`.
  - `TestUnreadableFile` and `TestUnreadableRoot` (not on Windows, not as root): one `Unreadable` entry, and `SourceUnreadable`.
  - `TestForgetKeeps90DaysThen12Months`: snapshots every 5 days for 600 days, made with `backup --time`, leave every snapshot from the last 90 days, one a month before that, and none older than 12 months and 90 days before the newest.
  - `TestForgetAfterLongPause`: three snapshots within 90 days of each other, all from 2024, are all kept.
  - `TestRenamedMachineStaysInOneGroup`: two backups with the same `Machine` give one group in `forget --json`.
  - `TestPruneAfterKilledBackup`: kill a backup slowed with `--limit-upload`, then `Prune` succeeds.
  - `TestCheckFindsDamage`: overwrite 4 bytes in a pack; `Check(ctx, 100)` gives `Damaged`.
  - `TestRestoreRefusesNonEmptyTarget`.
- [ ] **Step 2:** Run `go test ./internal/restic` and see them fail.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run the tests. Expected: `ok`.
- [ ] **Step 5:** Commit: `add backup, retention, check, keys and restore`.

### Task 5: Secrets, setup and recovery code

**Files:** Create `internal/secrets/secrets.go`, `keychain_darwin.go`, `dpapi_windows.go`, `file.go`, `internal/setup/setup.go`, `internal/state/state.go`; tests beside each

**Interfaces — Consumes:** `Repo`. **Produces:**

```go
// secrets
type Store interface{ Get(name string) (string, error); Set(name, value string) error; Delete(name string) error }
var ErrNotFound error
func Default(dir string) Store      // Keychain, DPAPI for the machine with a restricted file, or a 0600 file on Linux
const RepoKey, SMTPPassword = "repo-key", "smtp-password"

// state, saved as JSON through a temporary file and a rename
type State struct {
    MachineID string; RecoveryConfirmed bool
    Folders map[string]FolderState      // LastSuccess, LastAttempt time.Time; FailingFiles map[string]time.Time
    LastForget, LastPrune, LastTrial time.Time
    CleanupPaused bool; Problems map[string]Problem // Since, MailedAt time.Time; Text string
}
func Load(path string) (*State, error)  // a missing file gives an empty state; a damaged file is an error
func (s *State) Save(path string) error

// setup
func NewRecoveryCode() string           // 7 groups of 4 base32 characters: 140 random bits
func NormalizeCode(input string) string // upper case, no surrounding space, dashes restored
type Setup struct{ Repo func(password string) *restic.Repo; Secrets secrets.Store; State *state.State; StatePath string }
func (s *Setup) Begin(ctx context.Context) (code string, err error)
func (s *Setup) Confirm(ctx context.Context, typed string) error
func (s *Setup) Join(ctx context.Context, code string) error        // new machine, existing repository
```

- `Begin` stores a random 256-bit daily key before `Init`, so an interruption cannot lock us out. If the repository exists and the daily key opens it, it carries on. If the daily key does not open it, it returns an error that points to `Join` and changes nothing. It removes earlier keys with user `recovery`, then adds the new one and sets `RecoveryConfirmed` to false.
- `Confirm` opens the repository with the typed code. Only success sets `RecoveryConfirmed`.
- The restic password is the code exactly as shown, dashes included, so it works in restic without Rootcellar.
- Replacing a lost code is `Begin` and `Confirm` again.
- `Join` opens the repository with the code, adds a daily key, stores it and sets `RecoveryConfirmed`.

- [ ] **Step 1: Write failing tests**
  - `TestCodeShape` (`^([A-Z2-7]{4}-){6}[A-Z2-7]{4}$`) and `TestNormalizeCode` (lower case, spaces, missing dashes).
  - `TestConfirmWrongCode`: error, and `RecoveryConfirmed` stays false.
  - `TestBeginTwiceRevokesFirstCode`: the first code gives `WrongPassword`, the second opens.
  - `TestBeginAfterInterruptedInit`: the daily key is stored and the repository exists, but there is no recovery key; `Begin` succeeds.
  - `TestBeginOnForeignRepository`: error, and the repository's keys are unchanged.
  - `TestJoin`: works with an empty secrets store.
  - `TestStoreRoundTrip` on each system, and `TestStateSurvivesDamage`: a cut-off file gives an error, not an empty state.
- [ ] **Step 2:** Run `go test ./internal/secrets ./internal/state ./internal/setup` and see them fail.
- [ ] **Step 3:** Implement. On macOS, call `/usr/bin/security -i` and send the command on stdin, so the secret is not visible in the process list.
- [ ] **Step 4:** Run the tests on all three systems. Expected: `ok`.
- [ ] **Step 5:** Commit: `add secrets, state and recovery code setup`.

### Task 6: Engine

**Files:** Create `internal/engine/engine.go`, `trial.go`; test `engine_test.go`, `trial_test.go`

**Interfaces — Consumes:** `config.Config`, `state.State`, `restic.Repo`. **Produces:**

```go
type Repo interface { /* the methods of restic.Repo that the engine calls */ }
type Event struct{ Problem string; Kind restic.Kind; Folder, Text string; Solved bool }
type Engine struct{ Cfg *config.Config; State *state.State; StatePath string; Repo Repo; Now func() time.Time; Report func(Event); AfterTick func(ctx context.Context) }
func (e *Engine) Due(now time.Time) []config.Folder  // longest overdue first
func (e *Engine) Tick(ctx context.Context) error     // one pass: due backups, then cleanup, then trial
func (e *Engine) Run(ctx context.Context) error      // Tick every minute until ctx ends, each followed by AfterTick
func (e *Engine) ResumeCleanup(anyway bool) error    // after damage, if a check has read all data or anyway; reports it as solved
func Trial(ctx context.Context, r Repo, pick func(n int) int, tmp string) error
var ErrNotConfirmed error
```

- A folder is due when it has never succeeded, when `Every` has passed since `LastSuccess`, or when `LastSuccess` is in the future.
- After a failure, wait 5, 15 and then 60 minutes, counted from `LastAttempt`. `Offline` ends the current pass, as the other folders would fail too.
- `Forget` daily, `Prune` weekly followed by `Check(ctx, 5)`, `Trial` every 30 days. All wait until at least one backup has succeeded.
- `Damaged` or a failed trial sets `CleanupPaused`. Then neither `Forget` nor `Prune` runs until `rootcellar resume-cleanup`.
- `Trial` picks a random regular file of at most 100 MB from the newest snapshot of a random folder, restores it with verification to a temporary folder, compares its size with the snapshot, and removes it. On macOS and Linux, if the original still has the same size, modification time and change time, their SHA-256 must match too.
- State is saved after each operation.

- [ ] **Step 1: Write failing tests** with a fake `Repo` and clock
  - `TestNoBackupBeforeConfirmation`: `Tick` returns `ErrNotConfirmed` and calls nothing.
  - `TestDue`: never run, 3h59m, 4h, and a last success in the future.
  - `TestBackoff`: attempts at 0, 5, 20 and 80 minutes.
  - `TestOfflineStopsPass`: two due folders give one call.
  - `TestDamagePausesCleanup`: later days bring backups but no `Forget` or `Prune`.
  - `TestCleanupOrder`: `Forget`, `Prune`, `Check`.
  - `TestTrialDetectsMismatch`, and `TestTrialEmptySnapshot`: no file to pick is not an error.
- [ ] **Step 2:** Run `go test ./internal/engine` and see them fail.
- [ ] **Step 3:** Implement. Compare wall-clock times (`Round(0)`), because the monotonic clock can stop while a machine sleeps.
- [ ] **Step 4:** Run the tests. Expected: `ok`.
- [ ] **Step 5:** Commit: `add engine with schedule, cleanup and trial restore`.

### Task 7: Mail

**Files:** Create `internal/alert/alert.go`, `mail.go`; test `alert_test.go`, `mail_test.go`

**Interfaces — Consumes:** `engine.Event`, `state.State`, `config.Alert`. **Produces:**

```go
type Mailer interface{ Send(ctx context.Context, subject, body string) error }
type SMTP struct{ Cfg config.Alert; Password func() (string, error) }
type Alerter struct{ State *state.State; Cfg config.Alert; Mail Mailer; Now func() time.Time; Host string }
func (a *Alerter) Report(ev engine.Event)
func (a *Alerter) Flush(ctx context.Context) error // sends what is due, called after each Tick
```

| Kind | Mail |
| --- | --- |
| AuthRejected, HostKeyChanged, TargetFull, SourceMissing, SourceUnreadable, WrongPassword, NoRepository, Damaged, failed trial | At once |
| Offline, Locked, Interrupted, Unknown | When the folder has had no success for `no_success_for` |
| The same unreadable file | After 3 days |

One mail when a problem starts and one when it is solved. A problem solved before its mail was sent gives no mail. `MailedAt` is set only after a successful send, so a failed one is tried again at the next flush.

- [ ] **Step 1: Write failing tests**
  - `TestOneMailPerProblem`: 10 rejected logins and one success give two mails.
  - `TestOfflineWaitsThreeDays`: none at 2d23h, one at 3d.
  - `TestSolvedBeforeMail`: none.
  - `TestFailedSendIsRetried`.
  - `TestUnreadableFileWaitsThreeDays`: a file that is readable again in between starts over.
  - `TestSMTP` against a local test server: port 465 uses TLS, port 587 requires STARTTLS, and the password is never sent on an unencrypted connection.
- [ ] **Step 2:** Run `go test ./internal/alert` and see them fail.
- [ ] **Step 3:** Implement with `net/smtp`. The subject is `Rootcellar on <host>: <problem>`; the body says what happened, since when, and what to do.
- [ ] **Step 4:** Run the tests. Expected: `ok`.
- [ ] **Step 5:** Commit: `add mail for problems that need action`.

### Task 8: Command line and bundled restic

**Files:** Create `cmd/rootcellar/main.go`, `internal/bundle/bundle.go`, `internal/bundle/checksums.go`; test `internal/bundle/bundle_test.go`, `cmd/rootcellar/e2e_test.go`

**Interfaces — Produces:** `func bundle.Ensure(ctx context.Context, dir string) (path string, err error)`, which returns the pinned restic and downloads it from the official GitHub release when it is missing or its checksum is wrong. `checksums.go` holds the SHA-256 values from restic's `SHA256SUMS` for `darwin_amd64`, `darwin_arm64`, `windows_amd64` and `windows_arm64`, plus `linux_amd64` for tests.

| Command | Does |
| --- | --- |
| `setup` | Shows the SSH public key and the host key's fingerprint, asks for approval, then runs `Begin` and `Confirm` |
| `setup --join` | Asks for the recovery code and runs `Join` |
| `new-code` | Replaces the recovery code |
| `run` | Runs the engine until stopped |
| `backup [folder]` | Backs up now |
| `status` | Last success for each folder, open problems, paused cleanup |
| `snapshots <folder>` | Lists snapshots |
| `restore <snapshot> <path> --to <dir>` | Restores a file or folder |
| `check` | Checks the repository, reading 5 percent |
| `resume-cleanup` | Starts cleanup again after a problem |
| `test-mail` | Sends a test mail |

Data lives in `~/Library/Application Support/Rootcellar`, `%ProgramData%\Rootcellar`, or `--data-dir`. A lock file there stops two copies from running at once. Exit codes: 0 success, 1 failure, 2 wrong usage.

- [ ] **Step 1: Write failing tests**
  - `TestEnsureRejectsBadChecksum`: a test server with altered content gives an error and leaves no file.
  - `TestEndToEnd`, local target, all systems: setup, back up, change a file, back up, restore the old version, compare bytes.
  - `TestBackupBeforeSetup`: exit code 1, and the text names `rootcellar setup`.
  - `TestSecondCopyRefused`.
- [ ] **Step 2:** Run `go test ./...` and see them fail.
- [ ] **Step 3:** Implement with the standard `flag` package.
- [ ] **Step 4:** Run `go vet ./... && go test ./...` on all systems. Expected: `ok`.
- [ ] **Step 5:** Commit: `add command line and pinned restic`.

### Task 9: Tests on real machines

Needs a Mac, a Windows machine and a Storage Box sub-account. The owner runs it with the steps written here.

**Files:** Modify `docs/restic-behaviour.md`, `docs/design.md`

- [ ] **Step 1: Storage Box.** Run `setup` and `backup` with a relative path on port 23. Record the text a full sub-account quota gives, and add it to `Classify` with a test if it is new.
- [ ] **Step 2: Windows service.** Run `rootcellar run` as `SYSTEM` from Task Scheduler. Expected: a snapshot over SFTP. Repeat with `--use-fs-snapshot` and a file held open by another program.
- [ ] **Step 3: macOS.** Run it from a LaunchAgent with and without Full Disk Access, on Documents, Desktop and Photos. Expected without access: `SourceUnreadable`, not an empty success. Record whether access must be given to `rootcellar`, `restic` or both.
- [ ] **Step 4: Sleep.** Close the lid during a large backup. Expected: `Offline` or `Interrupted`, then a successful retry.
- [ ] **Step 5:** Write the results in both documents, tick the design's open points, and commit: `record results from real machines`.
