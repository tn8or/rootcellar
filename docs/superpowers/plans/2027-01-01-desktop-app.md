# Desktop App Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A person who receives a prepared setup can import it, see that backups work, choose folders and get files back, without the command line (ROOT-9).

**Architecture:** A Wails 3 program with one window and a tray icon. It holds no backup logic: a type `cli.App` in `internal/cli` offers the same steps as the commands, without questions or printed text, and the window calls it. The window is plain HTML, CSS and JavaScript without a framework or a build step. The app is a module of its own in `desktop/`, so the engine and the command line get no new dependencies.

**Tech Stack:** Go 1.27, `github.com/wailsapp/wails/v3` v3.2.0 (stable; only in `desktop/`), Playwright for the window.

**Spec:** `docs/design.md`, and the decisions below.

## Global Constraints

- The repository is public: no personal details, hostnames or real logs. Examples use `u12345` and `example.com`.
- Every Go, CSS and JavaScript file starts with the line `SPDX-License-Identifier: MPL-2.0` as a comment.
- Texts are plain English for someone without a technical background. They are short, and say what to do. All texts of the window are in one file, `desktop/ui/texts.js`, so that other languages can follow.
- The app never says that all is well unless it knows: no state, an old backup, or a service that does not run is shown as such.
- Nothing is left out in secret: what is not backed up can be seen in the app.
- No secret (password of a file, keys, mail password) is stored by the window, logged, or put in an error text or on a command line.
- The app runs with the rights of the person. Only `install` on Windows asks for an administrator.
- No open port, and nothing is fetched from the internet by the window: a Content-Security-Policy allows only the app's own files.
- No macOS or Windows assumptions in shared code, as Linux follows (ROOT-13).
- The look follows the system: its font, light and dark, its accent colour where the system gives it, no web page feel. Everything works with the keyboard and a screen reader.
- The command line behaves as before.

## Review Focus

- The app is opened before anything is set up, or while the service is stopped, starting, or cannot start.
- A wrong password, a damaged file, or a file from another setup at import: nothing is changed, and the text says what to do.
- The configuration has comments, unusual settings, or was changed by hand while the window was open: nothing is lost by a change in the app.
- Restore never overwrites a file that is there.
- Names with quotes, `<`, emoji and very long paths are shown as text, and never run as HTML.

## Decisions

- **Talking to the service:** through the files, the lock and the requests in the data folder, as the commands do, and not through a socket or named pipe as the design said. It works across users on Windows already, is tested, and opens nothing new. `docs/design.md` is changed to say so.
- **Same bundle on the Mac:** `Rootcellar.app` gets the app as its main program, `Contents/MacOS/rootcellar-app`, beside `rootcellar`, which the background job runs. So Full Disk Access is given once, to `dk.rootcellar.app`. The Dock icon shows only while the window is open.
- **Windows:** `rootcellar-app.exe` needs `rootcellar.exe` beside it until the installer (ROOT-22). It runs `rootcellar.exe install` through the system's question for an administrator.
- **Closing the window** hides it; the tray icon stays. Quitting the app does not stop backups, and says so once.
- **The app does not start at login by itself** before ROOT-22. Mails tell about failures without it.
- **Changing folders:** the app changes only the part of `config.yaml` that the person changed, keeps comments and order, checks the result as the commands do before it is saved, and refuses if the file was changed since it was read. Then the service is started again.
- **First setup without a prepared file** is not in this plan. The app says how: a prepared file, or `rootcellar setup`.

---

### Task 1: The shell, proven on both systems

**Files:** Create `desktop/{go.mod,main.go,tray.go,window.go}`, `desktop/ui/{index.html,style.css,app.js,texts.js}`. Modify `packaging/macos/{Info.plist,build.sh}`, `.github/workflows/{ci,mac-app}.yml`, `renovate.json` if it needs it.

**Interfaces — Produces:** `rootcellar-app --self-test <file>`: opens the window, waits until the page has loaded and called Go once, makes the tray icon, writes `{"window":true,"tray":true,"bridge":true}` to the file and ends with 0; ends with 1 after 30 seconds. In JavaScript, `bridge.call(name, args)` is the only way to Go.

- [ ] Window, tray icon (`assets/icon/tray*.png`, template on a Mac) with Open, Back up now and Quit, one instance only, hide on close, notifications when the state gets worse.
- [ ] `build.sh` builds both programs into the bundle; the install test of the signed app still passes.
- [ ] CI builds the app for both systems and runs the self-test there. Findings about Wails go in `docs/desktop.md`.

### Task 2: Status

**Files:** Create `internal/cli/app.go`, `app_status.go` and tests; the page in `desktop/ui/`; `desktop/ui/test/` with Playwright tests against a fake bridge.

**Interfaces — Produces:**

```go
type App struct{ ... }                       // not safe to use from two calls at once, except Overview
func NewApp(p Program, dataDir string) *App
func (a *App) Overview(ctx context.Context) (Overview, error)
func (a *App) BackUpNow(ctx context.Context, folder string) error // "" is all
func (a *App) Start(ctx context.Context) error
func (a *App) Stop(ctx context.Context) error

type Overview struct {
    Setup    string   // "none", "unfinished", "done", "broken"
    Level    string   // "ok", "working", "attention", "stopped", "unknown"
    Headline string   // one line: "Last backup 12 minutes ago"
    Service  string   // "running", "starting", "stopped", "missing", "window", "unknown"
    Folders  []Folder // path, last backup, next, progress, problem, number of unread files
    Problems []Problem // title, what to do, since
    LeftOut  []string // what is not backed up, in words
}
```

- [ ] Failing tests for each Level and Service, above all that `ok` needs a running service, no problem and a backup within `no_success_for` for every folder.
- [ ] `status` and `Overview` use the same functions for issues, times and progress, and cannot disagree.
- [ ] The page: state and headline first, then folders with progress, then problems with what to do. Updated every 2 seconds while visible. The tray icon and its first menu line show the Level.

### Task 3: First start with a prepared file

**Files:** Create `internal/cli/app_import.go` and tests; modify `internal/cli/{transfer,service}.go`; the pages.

**Interfaces — Produces:** `OpenSetup(ctx, path, password string) (Preview, error)`, `UseSetup(ctx) (Imported, error)`, `Install(ctx) (Installed, error)`, `OpenAccessSettings() error`. `Preview` has the folders, what is left out, the target in words, and whether it was converted from another system. Errors have a `Code` (`wrong-password`, `not-a-setup`, `other-setup`, `not-reachable`, `cancelled`, `other`), a text and what to do.

- [ ] Pages: choose or drop the file, type the password, see what will be backed up, start. On a Mac then Full Disk Access with a button to the page in System Settings, and the answer is shown when it is given.
- [ ] Windows: `install` is run through `runas` without a console window, with its result in a file that only administrators and the person can write. A person who says no gets back to the page, and nothing is half done.
- [ ] If there are backups already, the app offers restore before it starts new ones, as `import` does.
- [ ] `import` and `install` use the same steps; their texts are unchanged.

### Task 4: Folders and what is left out

**Files:** Create `internal/config/edit.go`, `internal/cli/app_folders.go` and tests; the page.

**Interfaces — Produces:** `config.Edit(text []byte, change Change) ([]byte, error)` on the YAML nodes; `Folders(ctx)`, `SaveFolders(ctx, Change, version string) error`.

- [ ] Add and remove a folder, change how often, edit the exclude rules for all folders and for one. Removing a folder says that its backups are kept, and for how long by the rules.
- [ ] Failing tests first: comments, order, quotes and unknown-but-valid settings are kept byte for byte outside the change; a file changed since it was read is refused; overlap and bad rules are refused with the text of the command line.
- [ ] Suggested rules are shown as such, and every rule can be seen and removed.

### Task 5: History and getting files back

**Files:** Create `internal/cli/app_restore.go` and tests; modify `internal/restic/repo.go` for listing a folder in a snapshot; the pages.

**Interfaces — Produces:** `Snapshots(ctx, folder)`, `List(ctx, snapshot, path)`, `Restore(ctx, snapshot, path, into string) (Restored, error)` with progress and cancel.

- [ ] Choose a time, browse folders, choose a file or folder, choose where to. The suggestion is a new folder on the Desktop. Existing files are never overwritten.
- [ ] Listing works while a backup runs, and a slow server shows that it is working and can be cancelled.
- [ ] Afterwards: what was restored, and a button that opens the folder.

### Task 6: Proof and documents

- [ ] On GitHub's Mac and Windows machines: import a prepared file through `App`, install, back up, restore and compare, with the real programs; the self-test of the packaged app.
- [ ] `docs/design.md` (talking to the service, the bundle), `docs/desktop.md`, README with one picture of the window, the release `dev` with `rootcellar-app.exe`.
- [ ] CI is green on all systems. Whole-branch review, then ready for merging.

## After the build, on real computers

- Tommy: import, status, folders and restore on the Mac and the PC; light and dark; the tray icon after sleep.
- A person who has not seen Rootcellar before: import and restore without help.
