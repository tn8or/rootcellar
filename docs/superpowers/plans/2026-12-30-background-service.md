# Background Service Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Backups run after a restart on Windows and macOS with nobody starting them, and files that are in use are backed up on Windows.

**Architecture:** The engine stays as it is. A new package `internal/service` installs, starts and stops a background job: a Windows service as SYSTEM, or a LaunchAgent on macOS. The job runs the same `run` command as a person does. Part A (macOS) and Part B (Windows) are two pull requests, and Part A is complete without Part B.

**Tech Stack:** Go 1.27, `golang.org/x/sys/windows/svc` and `svc/mgr` (already in go.mod), restic 0.19.1, `launchctl`, `codesign`, `notarytool`.

**Spec:** `docs/design.md`, and the trials in `docs/restic-behaviour.md`, "In the background" (PR 20)

## Global Constraints

- The repository is public: no personal details, hostnames or real logs. Examples use `u12345` and `example.com`.
- Every Go file starts with `// SPDX-License-Identifier: MPL-2.0`.
- No secret in arguments, logs, state or error text.
- Texts are plain English for someone without a technical background.
- Exit codes: 0 success, 1 failure, 2 wrong usage.
- Nothing is left out in secret: `status` tells when open files could not be read, or macOS refuses access.
- What runs as SYSTEM, and restic for it, must be in a folder that only administrators can change.
- Tests that install a service run only when `ROOTCELLAR_SERVICE_TEST=1`, which only CI sets.
- Names that cannot change later: Windows service `Rootcellar`; macOS bundle `dk.rootcellar.app`, launchd label `dk.rootcellar.agent`.

## Review Focus

- `install` while `rootcellar run` is open in a window: it says so and changes nothing.
- The administrator who approves is not the person who made the setup: `~` is still that person's folder.
- The computer shuts down during a backup: the service stops within Windows' limit, the next start goes on, and no shadow copy is left.
- `install` again with a newer program: it replaces the old one and starts it, also while a backup runs.
- A shadow copy cannot be made: the backup is still made, and `status` says that open files may be missing.

## Decisions

- **Commands:** `install`, `uninstall`, `start` and `stop`. `install` is also the update. `uninstall` keeps the data folder and says where it is.
- **Home folder:** `setup` and `import` write the user's home folder to the file `home` in the data folder, and all commands read `~` from there. For a setup made before this, `install` shows the folders it will back up and asks if they are right before it writes the file.
- **Who controls it:** `install` and `uninstall` need an administrator on Windows. The person who made the setup may start and stop the service without one.
- **What that means on Windows:** the person who can edit the configuration can have any file on the computer backed up, and can restore it. `install` says so, and the design documents it.
- **VSS needs no setting:** it is used whenever the program has the rights, which the service always has.
- **Mac:** a bundle without a window, in `/Applications`, or `~/Applications` without the rights. The desktop app (ROOT-9) will use the same bundle ID, so Full Disk Access stays.

---

# Part A: macOS (branch `ROOT-5-mac-agent`)

### Task 1: The commands and the log

**Files:** Create `internal/logfile/logfile.go`, `internal/service/service.go`, `internal/service/service_other.go`, `internal/cli/service.go`. Modify `internal/datadir/datadir.go`, `internal/cli/{cli,run,session,status}.go`, `cmd/rootcellar/main.go`. Tests beside each.

**Interfaces — Produces:**

```go
func (d Dir) Log() string // "service.log"
func logfile.Open(path string, max int64) (io.WriteCloser, error) // at max bytes, path becomes path+".old"

package service

// Manager installs and controls the background job of this system.
type Manager interface {
	Check() error // nil if Install can work: the right program, the right user
	Install(ctx context.Context, j Job) (program string, err error) // also replaces; does not start it
	Uninstall(ctx context.Context) error
	Start(ctx context.Context) error
	Stop(ctx context.Context) error // returns when it has stopped; no error if it did not run
	Query() (Status, error)
}
type Status struct{ Installed, Running bool }
type Job struct {
	DataDir string // "" for the default
	User    string // only on Windows
}
func New() Manager
var ErrNotSupported error // from service_other.go

// in cli.Program
Service service.Manager
Hosted  bool // started by the system, not a person
```

- `install` in order: `Check`; the setup is finished; show the folders that are backed up; `Stop`, if it runs; take the lock, which only another copy can now hold, and then start the job again if it ran, and refuse; `Install`; let go of the lock; `Start`; wait up to 60 seconds until `Dir.Holder` is `run` with this configuration. If it is not, show the last 20 lines of the log and fail.
- It ends with: `Rootcellar now runs in the background, also after a restart.`, the full path of the installed program, and `rootcellar status`.
- `uninstall` keeps the data folder, and says where it is and that the backups are still at the target. `stop` says that it starts again after the next restart or login, or with `rootcellar start`. `start` and `stop` without an installation say `rootcellar install`.
- `run` with `Hosted` writes its log to `Dir.Log()`, at most 5 MB in each of two files. Otherwise nothing changes.
- `status`: `Rootcellar runs in the background.` when the job runs, and `Rootcellar is installed, but stopped, so nothing is backed up by itself. Start it with "rootcellar start".` Where texts say to stop, or to stop and restart, the program, they name `rootcellar stop` and `rootcellar start` if it is installed. A `Query` that fails must not stop `status`.

- [ ] Failing tests with a fake `Manager`: the order above; each refusal changes nothing; another copy in a window means that nothing is replaced and a job that ran is started again; a job that never takes the lock gives the log and exit code 1; each text of `status`; `TestLogIsReplacedWhenFull` (two files, neither above `max`, no line lost at the change); a log that is a folder or cannot be written does not stop the backups.
- [ ] Implement. Commit.

### Task 2: The signed app bundle

**Files:** Create `packaging/macos/Info.plist`, `packaging/macos/build.sh`, `.github/workflows/mac-app.yml`. Modify `.github/workflows/ci.yml`, `README.md`.

- `build.sh <version> <identity> <output folder>` makes `Rootcellar.app`: bundle ID `dk.rootcellar.app`, program `Contents/MacOS/rootcellar` for arm64 and amd64 in one file, `assets/icon/rootcellar.icns`, `LSUIElement`, hardened runtime. Identity `-` signs without a certificate and without a timestamp. `rootcellar version` in it still knows the commit.
- `ci.yml` builds with identity `-` on macOS for every pull request, runs `codesign --verify --strict`, starts the program, and offers `Rootcellar.app` as a zip made with `ditto -c -k --keepParent`.
- `mac-app.yml` runs on pushes to `main` and `ROOT-5-mac-agent`, uses the environment `signing`, and is apart from CI as Apple can take long. Secrets: `MACOS_CERTIFICATE` (base64 of the .p12), `MACOS_CERTIFICATE_PASSWORD`, `NOTARY_KEY` (text of the .p8), `NOTARY_KEY_ID`, `NOTARY_ISSUER_ID`. They are only in the environment of the steps that need them. The keychain is temporary, and it and the key files are deleted also after a failure.
- It checks: `codesign --verify --strict --deep`; a Team ID; two builds with different versions have the same designated requirement, which names `dk.rootcellar.app` and the Team ID; `notarytool submit --wait --timeout 45m`; `stapler staple` and `validate`; `spctl -a -t exec -vv` accepts it.
- If Apple has not answered in time, the app is offered without a ticket, with a warning and the submission ID, and the job does not fail. If Apple refuses, it shows Apple's log and fails.
- On `main` it puts `Rootcellar-mac.zip` on the release `dev`.

- [ ] Write and run it until the job on the branch is green. Commit.

### Task 3: The LaunchAgent

**Files:** Create `internal/service/service_darwin.go` and tests, `cmd/rootcellar/service_darwin_test.go`. Modify `cmd/rootcellar/main.go`, `.github/workflows/{ci,mac-app}.yml`, `README.md`.

- `Install` copies the bundle that the program is in to `/Applications`, or `~/Applications` if the user may not write there, beside the old one and then swaps them. Run from the installed copy, it only writes the job again. It writes `~/Library/LaunchAgents/dk.rootcellar.agent.plist`: `ProgramArguments` with `run` and `--data-dir` if given, `RunAtLoad`, `KeepAlive` with `SuccessfulExit` false, `ThrottleInterval` 60, `ExitTimeOut` 45, `ProcessType` `Standard`, `AssociatedBundleIdentifiers`, and the variable `ROOTCELLAR_HOSTED=1`, from which `main` sets `Hosted`. Paths are escaped for XML.
- `Start` is `launchctl bootstrap gui/<uid> <plist>`, `Stop` is `bootout` and then waits until the job is gone, `Query` is `launchctl print`.
- `Check` refuses root, and a program outside `Rootcellar.app`, with the link to `Rootcellar-mac.zip` on the release `dev`.

- [ ] Tests without launchctl: the plist for a data folder with spaces, `&` and `<`; the swap leaves the old app if the copy fails.
- [ ] CI test on macOS with `ROOTCELLAR_SERVICE_TEST=1`, a data folder of its own and a target in a folder: `install`, a backup that nobody asked for, `stop`, `start`, `install` again while a large backup runs, `uninstall` leaves the data folder. The job after a `kill -9` is started again by launchd.
- [ ] `mac-app.yml` marks the notarized zip as downloaded (`com.apple.quarantine`), unpacks it, installs from it and sees the agent run.
- [ ] Commit.

### Task 4: Full Disk Access

**Files:** Create `internal/access/access_{darwin,other}.go`. Modify `internal/restic/errors.go`, `internal/engine/engine.go`, `internal/alert/{alert,explain}.go`, `internal/cli/{service,status,session}.go`, `README.md`, `docs/design.md`.

```go
func access.Refused(folders []string) (path string, refused bool) // looks in ~/Library/{Safari,Mail,Messages}, only those inside folders
restic.NoFullAccess                                               // a Kind, with mail at once
engine.AccessProblem = "access"                                   // an Event.Problem that is not about one folder
Engine.Access func() (path string, refused bool)                  // may be nil; asked when Run starts and before each backup
```

- A probe counts as refused only for "operation not permitted" or "permission denied". One that is missing tells nothing.
- [ ] Failing tests: a refused probe reports the problem and the backup still runs; one mail at once and one when it is solved; a folder that is missing or outside the configuration reports nothing; `status` shows it with what to do.
- [ ] What to do: `Open System Settings, Privacy & Security, Full Disk Access, and turn on Rootcellar. Then run "rootcellar stop" and "rootcellar start".` macOS gives a running program the access only after a restart.
- [ ] `install`: if the agent reports the problem after its start, it opens that page in System Settings, tells what to turn on, waits for Enter, restarts the agent and says if it worked. Only the agent's answer counts, as the terminal has its own access. Without the access it still succeeds, and says what is not backed up.
- [ ] Documents. Whole-branch review, ready for merging.

---

# Part B: Windows (branch `ROOT-5-windows-service`, on top of Part A)

### Task 5: The home folder

**Files:** Modify `internal/datadir/datadir.go`, `internal/config/config.go`, `internal/cli/{session,setup,transfer,restore}.go`. Tests beside each.

**Interfaces — Produces:**

```go
func (d Dir) Home() (string, error)      // the file "home", or os.UserHomeDir if there is none
func (d Dir) SetHome(home string) error
func config.Load(path, home string) (*Config, error)
```

- [ ] Failing tests: `TestHomeIsThatOfTheSetup` (after `SetHome("/home/anna")`, a config with `~/Documents` gives `/home/anna/Documents`, whatever `HOME` is); `TestSetupAndImportSaveHome`; `TestHomeWithoutFile`.
- [ ] Implement. `setup` and `import` never change a `home` that is there.
- [ ] `go test ./internal/...` passes. Commit.

### Task 6: Shadow copies

**Files:** Modify `internal/restic/repo.go`, `internal/alert/{alert,issues}.go`, `internal/state/state.go`, `internal/engine/engine.go`, `internal/cli/{session,status}.go`. Create `internal/restic/snapshot_{windows,other}.go`.

**Interfaces — Produces:**

```go
var restic.CanSnapshot func() bool     // Windows, and SYSTEM or an elevated administrator
Repo.Snapshot bool                     // adds --use-fs-snapshot
BackupResult.NoSnapshot string         // restic's reason when no shadow copy was made
state.Folder.NoSnapshot string         // from the newest backup
Alerter.ReadsOpenFiles bool            // from CanSnapshot
```

- [ ] Failing tests: the argument is there only with `Snapshot`; an error line with `failed to create snapshot for [c:\]` sets `NoSnapshot`, is not in `Unreadable`, and the backup succeeds; `status` then says `Windows could not make a shadow copy, so files that were in use may be missing.`; with `ReadsOpenFiles`, locked files in AppData give a mail after 3 days like all others, and without it they still give none.
- [ ] Windows test, skipped unless elevated: a file opened without sharing is in the snapshot with the right content.
- [ ] Implement and commit.

### Task 7: The service

**Files:** Create `internal/service/service_windows.go` and tests. Modify `internal/cli/service.go`, `cmd/rootcellar/main.go`.

**Interfaces:** Consumes `service.Manager`, `Program.Hosted` and the command `install` from Task 1, `Dir.Home` from Task 5.

- Service: account LocalSystem, automatic with delayed start, restart 1 minute after a failure, command `"C:\Program Files\Rootcellar\rootcellar.exe" run`, plus `--data-dir` if given. The person who made the setup (`Job.User`, a SID) may start and stop it. The program is written beside the old one and renamed after the service has stopped.
- `main` runs under `svc.Run` when `svc.IsWindowsService()`. Stop and Shutdown cancel the context, and StopPending is reported until `run` returns.
- Hosted on Windows, `bundle.Ensure` uses `C:\Program Files\Rootcellar\restic` instead of the data folder.
- `install` needs an administrator, and shows the note about access from Decisions before it asks.
- A folder or target on a mapped drive letter is refused by `install`, with `\\server\share` as the way to write it. A share is allowed, as in the design, but SYSTEM reaches it as the computer and not as the user, which many home servers refuse. So `install` warns about that, and when the service has started it reports if a share could not be opened. A login to a share for the service needs its own design.
- [ ] Failing tests: a mapped drive letter is refused and changes nothing; a share gives the warning and, if the service cannot open it, the error; no administrator, nothing changed.
- [ ] Implement and commit.

### Task 8: Proof on a real Windows machine

**Files:** Create `cmd/rootcellar/service_windows_test.go`. Modify `.github/workflows/ci.yml` (a job `service` on `windows-latest` with `ROOTCELLAR_SERVICE_TEST=1`), `README.md`, `docs/design.md`, `docs/restic-behaviour.md`.

- [ ] `TestServiceBacksUpOpenFiles`: set up as the user with a target in a folder, `install`, hold a file open without sharing, wait for the backup, restore it and compare. `NTUSER.DAT` is in the snapshot. `status` run by the user shows the backup, and a requested `backup` is done by the service.
- [ ] `TestStopDuringBackup`: `stop` during a large backup ends within 20 seconds, `vssadmin list shadows` shows none of ours, and the backup succeeds after `start`.
- [ ] `TestInstallAgain`: replaces the program while a backup runs. `uninstall` removes service and program and leaves the data folder.
- [ ] A standard user cannot write to `C:\Program Files\Rootcellar`, checked from its access list.
- [ ] Documents: how to install, that restic has moved so a Defender exclusion needs the new path, and what the setup's owner can read.
- [ ] CI is green on all three systems. Whole-branch review, then ready for merging.

---

## After the build, on real computers

1. Mac: `install`, give Full Disk Access once, restart and log in, and do not start anything. `status` shows a new backup. Then `install` a newer signed version: the access must still be there. This closes the open point in `docs/design.md`.
2. Windows: the same without that access, and the 156 locked files are gone from the list.
