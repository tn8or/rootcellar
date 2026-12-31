# Background Service Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Backups run after a restart on Windows and macOS with nobody starting them, and files that are in use are backed up on Windows.

**Architecture:** The engine stays as it is. A new package `internal/service` installs, starts and stops a background job: a Windows service as SYSTEM, or a LaunchAgent on macOS. The job runs the same `run` command as a person does. Part A (Windows) and Part B (macOS) are two pull requests, and Part A is complete without Part B.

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

# Part A: Windows (branch `ROOT-5-windows-service`)

### Task 1: The home folder and the log

**Files:** Create `internal/logfile/logfile.go`. Modify `internal/datadir/datadir.go`, `internal/config/config.go`, `internal/cli/{session,setup,transfer,restore}.go`. Tests beside each.

**Interfaces — Produces:**

```go
func (d Dir) Home() (string, error)      // the file "home", or os.UserHomeDir if there is none
func (d Dir) SetHome(home string) error
func (d Dir) Log() string                // "service.log"
func config.Load(path, home string) (*Config, error)
func logfile.Open(path string, max int64) (io.WriteCloser, error) // at max bytes, path becomes path+".old"
```

- [ ] Failing tests: `TestHomeIsThatOfTheSetup` (after `SetHome("/home/anna")`, a config with `~/Documents` gives `/home/anna/Documents`, whatever `HOME` is); `TestSetupAndImportSaveHome`; `TestHomeWithoutFile`; `TestLogIsReplacedWhenFull` (two files, neither above `max`, no line lost at the change).
- [ ] Implement. `setup` and `import` never change a `home` that is there.
- [ ] `go test ./internal/...` passes. Commit.

### Task 2: Shadow copies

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

### Task 3: The service

**Files:** Create `internal/service/service.go` (shared types), `service_windows.go`, `service_other.go`. Modify `cmd/rootcellar/main.go`, `internal/cli/cli.go`. Create `internal/cli/service.go`.

**Interfaces — Produces:**

```go
package service

type Status struct{ Installed, Running bool }
type Job struct {
	Program string // the program to copy into place
	DataDir string // "" for the default
	User    string // SID of the setup's owner, who may start and stop it
}
func Install(ctx context.Context, j Job) (program string, err error)
func Uninstall(ctx context.Context) error
func Start(ctx context.Context) error
func Stop(ctx context.Context) error      // waits until it has stopped
func Query() (Status, error)
func Hosted() bool                        // started by the system, not a person
func Host(run func(context.Context) int) int
var ErrNeedAdministrator, ErrNotInstalled error
```

- Service: account LocalSystem, automatic with delayed start, restart 1 minute after a failure, command `"C:\Program Files\Rootcellar\rootcellar.exe" run`, plus `--data-dir` if given. The program is written beside the old one and renamed after the service has stopped.
- `Host` cancels the context on Stop and Shutdown, and reports StopPending until `run` returns. `run` logs to `Dir.Log()` when hosted, at most 5 MB.
- Hosted on Windows, `bundle.Ensure` uses `C:\Program Files\Rootcellar\restic` instead of the data folder.
- `install` in order: is it an administrator; is the setup finished; show the folders and the note about access; stop the service if it runs; take the lock, which only another copy can now hold, and then start the service again if it ran, and refuse; copy, register, let go of the lock, start; wait up to 60 seconds for the service to hold the lock with this configuration. If it does not, it shows the end of the log and fails.
- A folder or target on a mapped drive letter is refused by `install`, with `\\server\share` as the way to write it. A share is allowed, as in the design, but SYSTEM reaches it as the computer and not as the user, which many home servers refuse. So `install` warns about that, and when the service has started it reports if a share could not be opened. A login to a share for the service needs its own design.
- `status` says `Rootcellar runs in the background.`, or that it is installed but stopped, with `rootcellar start`. Texts that say "stop it and restart it" name `rootcellar stop` and `rootcellar start` when it is installed.

- [ ] Failing tests of the command with a fake service: the order above, each refusal changes nothing, and exit codes. An update stops a running service first. With another copy in a window, nothing is replaced, and a service that ran is started again. A mapped drive letter is refused, and a share gives the warning and, if the service cannot open it, the error.
- [ ] Implement and commit.

### Task 4: Proof on a real Windows machine

**Files:** Create `cmd/rootcellar/service_windows_test.go`. Modify `.github/workflows/ci.yml` (a job `service` on `windows-latest` with `ROOTCELLAR_SERVICE_TEST=1`), `README.md`, `docs/design.md`, `docs/restic-behaviour.md`.

- [ ] `TestServiceBacksUpOpenFiles`: set up as the user with a target in a folder, `install`, hold a file open without sharing, wait for the backup, restore it and compare. `NTUSER.DAT` is in the snapshot. `status` run by the user shows the backup, and a requested `backup` is done by the service.
- [ ] `TestStopDuringBackup`: `stop` during a large backup ends within 20 seconds, `vssadmin list shadows` shows none of ours, and the backup succeeds after `start`.
- [ ] `TestInstallAgain`: replaces the program while a backup runs. `uninstall` removes service and program and leaves the data folder.
- [ ] A standard user cannot write to `C:\Program Files\Rootcellar`, checked from its access list.
- [ ] Documents: how to install, that restic has moved so a Defender exclusion needs the new path, and what the setup's owner can read.
- [ ] CI is green on all three systems. Whole-branch review, then ready for merging.

---

# Part B: macOS (branch `ROOT-5-mac-agent`, on top of Part A)

### Task 5: The signed app bundle

**Files:** Create `packaging/macos/Info.plist`, `packaging/macos/build.sh`. Modify `.github/workflows/ci.yml`.

- `build.sh <version> <identity>` makes `Rootcellar.app` with a program for both processors, `rootcellar.icns`, `LSUIElement`, hardened runtime and timestamp. Identity `-` signs without a certificate, for pull requests from others and local builds.
- Secrets come from the GitHub environment `signing`: `MACOS_CERTIFICATE` (base64 of the .p12), `MACOS_CERTIFICATE_PASSWORD`, `NOTARY_KEY` (text of the .p8), `NOTARY_KEY_ID`, `NOTARY_ISSUER_ID`. The keychain in CI is temporary and always deleted. Only a job for `main` or `ROOT-5-mac-agent` uses the environment.
- [ ] CI checks: `codesign --verify --strict`; the signature has a Team ID; `spctl -a -t exec` accepts the app; the notarization ticket is stapled; two builds have the same designated requirement.
- [ ] `publish` adds `Rootcellar-mac.zip` to the release `dev`.
- [ ] Without the secrets, the job builds unsigned, says so, and the rest of Part B goes on. The branch is then not marked ready.

### Task 6: The LaunchAgent

**Files:** Create `internal/service/service_darwin.go`. Modify `internal/cli/service.go`.

- `Install` copies the bundle that the program is in, writes `~/Library/LaunchAgents/dk.rootcellar.agent.plist` (`RunAtLoad`, `KeepAlive` unless it ended well, `ThrottleInterval` 60) and runs `launchctl bootstrap gui/<uid>`. It never runs as root. A program outside a bundle is refused with the link to the download.
- [ ] CI test on macOS with a data folder of its own: install, backup, `stop`, `start`, install again, `uninstall`.

### Task 7: Full Disk Access

**Files:** Create `internal/access/access_{darwin,other}.go`. Modify `internal/restic/errors.go`, `internal/engine/engine.go`, `internal/alert/explain.go`, `internal/cli/{service,status}.go`.

```go
func access.Refused(folders []string) (path string, refused bool) // looks in ~/Library/{Safari,Mail,Messages}, only those inside folders
restic.NoFullAccess // a Kind, with mail at once
```

- [ ] Failing tests: a refused folder reports the problem before the backup, the backup still runs, one mail is sent at once and one when it is solved; a folder that is missing or outside the configuration reports nothing.
- [ ] `install` opens the right page in System Settings and tells what to turn on. As the terminal has its own access, only the agent's answer counts, which `status` shows.
- [ ] Documents, whole-branch review, ready for merging.

---

## After the build, on real computers

1. Windows: `install`, restart, do not start anything. `status` shows a new backup, and the 156 locked files are gone from the list.
2. Mac: the same, with Full Disk Access given once. Then `install` a newer signed version: the access must still be there. This closes the open point in `docs/design.md`.
