# The desktop app

`rootcellar-app` is the window and the icon in the menu bar or the notification area. It makes no backups itself: `rootcellar` does, in the background. [The design](design.md) says what the app does for the person, and [the plan](superpowers/plans/2027-01-01-desktop-app.md) what is still to come.

The code is in `desktop/`, a Go module of its own, so that the command line and the service need nothing of Wails. It uses the rest of the repository through a `replace` in its `go.mod`. `go vet ./...` and `go test ./...` in the root do not see it.

## Build and test

| | Command | Needs |
| --- | --- | --- |
| Mac | `packaging/macos/build.sh 0.1.0 - /tmp/app` | A Mac with Apple's developer tools, as Wails uses cgo there |
| Windows | `packaging/windows/build.sh 0.1.0 /tmp/app` | Nothing but Go and bash. It can be built on any system |
| Tests without a window | `cd desktop && go test ./internal/... ./ui` | Any system |
| Tests with a window | `cd desktop && ROOTCELLAR_WINDOW=<the program> go test -tags production -run '^TestWindow' .` | The system that the program is for |

The command `wails3` is not used. The tag `production` must be: without it, Wails builds the window with developer tools.

`rootcellar-app --self-test <file>` opens the window, waits until the page has called Go, looks for the tray icon, tries to leave the page, and hides the window. The file must not be there before. It writes `{"window":true,"tray":true,"bridge":true}` and ends with 0. If anything fails, or after 30 seconds, it ends with 1, and `detail` in the file says why. CI runs it on both systems.

The page can also be opened in any browser, without Go: `node desktop/ui/test/server.cjs attention` shows one of the states in `desktop/ui/test/states.json`. `node --test desktop/ui/test/page.test.cjs` tests the page so, with Playwright and its Chromium, and CI does too. With `PICTURES=<folder>`, it saves how each state looks in light and dark. Go checks that `states.json` has the same fields as what the program sends.

## The page and Go

- `bridge.call(name, args)` in `bridge.js` is the only way from the page to Go. It posts JSON to `/bridge`, and `desktop/internal/bridge` runs the function with that name. Only names on the list in `newShell` exist.
- Wails has a way of its own, `/wails/runtime`, with which a page can open files, read the clipboard and more. It answers 404 here, as our handler stands in front of it. So Go cannot send events to the page either: the page asks.
- A call can be 1 MiB at most, as WebView2 cuts longer ones at about 2 MB.
- All texts of the window are in `texts.js`. Those of the tray icon, the menus and the dialogs are in Go.

## How the state is found

`cli.App` in `internal/cli` is what the window uses. `App.Overview` and the command `status` use the same functions for how Rootcellar runs, what is wrong, times and progress, so they cannot disagree.

- **Order:** `look.decide` in `app_status.go` decides what comes first: stopped, attention, unknown, working, ok. What is wrong comes before what goes on, and "ok" needs the background job, no problem, and a backup of every folder that is new enough. That is `no_success_for`, or for a folder with a longer interval that interval plus `no_success_for`, as for the mails.
- **A problem that the backup that runs now may solve** is a note and not a problem until that has ended, as in `status`.
- **Cheap:** the page asks every 2 seconds while it can be seen, and the tray icon every 30 seconds otherwise. Each time reads a few files in the data folder. The system is asked about the background job at most every 10 seconds, or when the lock has changed, as that starts `launchctl` on a Mac. The disks with the folders and the target are only looked at when the configuration has changed, and again every 5 minutes, or 30 seconds after an error. Nobody waits more than a second for them, as they may be on a network, and the last result counts until there is a new one.
- **No secrets are read.** Whether the password for mail is missing is what the running copy has written in the lock.
- **The lock** has what the running copy found when it started: if it could open the backups and the network shares, and since when it runs. What it found is a problem until a backup has succeeded after that. No network is only a note. A backup that is not finished runs only if it began after that time, as one from before was cut off. So if the clock is set back after the start, a backup that runs is not shown before the clock has passed that time again. The lock is read before the state file.
- **A copy without a job:** if the background job was removed, or is for another setup, while its copy still runs, backups end at the next restart. That is a problem too.
- **An old answer is not shown:** the page says that it is looking when its last answer is more than 10 seconds old, as when the window is opened again or the computer has slept. The tray icon is unknown after 90 seconds without an answer, also while one is being waited for. Both go by the clock, as timers stand still while the computer sleeps.
- **How long "starting" has lasted** is counted from look to look, so that time asleep does not count.
- **Files that are read all the time:** Windows does not let a file be replaced while a program reads it in the usual way, and then the service could not save its state. So what the service writes must be read with `atomicfile.Read`, which opens it in a way that allows it.
- **The tray icon** has a mark of its own shape for each level but "ok", and is pale when the state is not known. `status.IconFor` draws it from the two files in `assets/icon`.
- **Notifications** come once for each new cause, also if something else has been wrong for long. A cause that was gone for an hour is new again. There are none about what was there when the app was opened, or about what may go away by itself, such as no network, before it has lasted too long. `alert.Issue.Waits` tells which those are.

### Codes

The texts from Go are in English. So that the window can have them in another language later, `headlineCode` and the `code` of each problem and note say in a word or two what the text does. They must never change their meaning. A language that lacks one shows the English text.

| Code | Where |
|---|---|
| `last-backup`, `all-backed-up` | Headline of "ok" |
| `backing-up`, `starting`, `soon`, `first-backup` | Headline of "working" |
| `problems` | Headline, when there is more than one. With one, it has the code of that |
| `unknown`, `none`, `unfinished` | Headline: the state is not known, nothing is set up, the setup is not finished |
| `stopped`, `missing`, `does-not-start`, `older`, `window`, `not-installed` | Problem with how Rootcellar runs |
| `settings`, `state`, `newer-version`, `refused` | Problem: a file of Rootcellar cannot be used |
| The names in `kindNames` in `internal/restic/errors.go`, such as `auth-rejected` | Problem with a backup or the target |
| `files`, `overdue`, `share`, `clock`, `mail`, `mail-password` | Other problems |
| `forget-`, `prune-`, `check-` or `trial-`, followed by a name in `kindNames` or `overdue` | Problem with the upkeep |
| `before-` followed by the code of a problem | Note: it was so before the backup that runs now |
| `busy`, `job-unknown`, `started-offline`, `last-mail`, `no-mail`, `cleanup-paused` | Other notes |

### Quit

Each way to quit asks `quit.Gate`: the icon, the menu, the Dock, and the system when the person logs out. If Rootcellar is just being stopped and started again, the app waits for that, so that the backups are not left stopped. It waits 4 seconds without a word, then shows a text, and quits by itself when it is done or after a minute. On a Mac, a logout is then called off, and the person must log out again. Windows ends the app after about 5 seconds.

## What the window may do

- **Nothing from elsewhere:** the Content-Security-Policy allows only the files in the program. It does not stop the window itself from going to another page, and Wails has no setting for that. On a Mac we add the missing method to the class of Wails that decides it, and the program logs an error if Wails has changed so that this fails. On Windows, WebView2 is started so that it finds no other computer and uses no proxy. A company's policy for Edge can still set a proxy. On both, the window goes back if it ever shows another page. The self-test tries it.
- **No permissions:** camera, microphone, location, notifications and clipboard are refused. On Windows, Wails allows all of them if none is named.
- **No Reload, no developer tools:** the context menu is off, and so is the menu bar of Wails on a Mac, which has Reload and a link to Wails.
- **No updater:** Wails has one that replaces files when the variable `WAILS_UPDATER_HELPER` is `1`, also in a program that does not use it. `application.New` looks at it first of all. Another program could start the app that way, and use the access to files that macOS has given it. So `main` begins with `forgetOrders`, which removes all variables that begin with `WAILS_`, and also `WEBVIEW2_`, as they can make WebView2 open a port. A test starts the app with the variables of the updater and two files. Look for `os.Getenv` in Wails at each new version.
- **No entitlements:** the window works with the hardened runtime and without any. The web page runs in processes of Apple, which have their own.

## On a Mac

- The bundle has two programs. `rootcellar-app` is the one that opens, and `rootcellar` is the command that launchd runs. Both are signed as `dk.rootcellar.app`, so they have the same designated requirement.
- **Full Disk Access:** macOS takes `rootcellar` for the app around it. This was tried in CI on macOS 26, with a small app whose second program was started by launchd: the log of `tccd` names the app as the one that asks. The trial asked for another access than Full Disk Access, and GitHub's Macs refuse nothing, so it must still be seen on a real Mac.
- The icon is in the Dock only while the window is open. `dock.ShowAppIcon` waits for the main thread, so it must not be called on it.
- The icon in the menu bar cannot have a tooltip in Wails.
- macOS asks the person about notifications the first time one is sent.
- Wails tells the linker that the program is for macOS 10.13. `build.sh` corrects it to 13, and CI checks it.
- An app that is open goes on when `install` replaces it. It looks every 10 seconds if it was replaced, and when the window is hidden, it ends and starts the new one with `--hidden`.

## On Windows

- The program is built without cgo and does not open a console. Its icon, version and manifest are made by `desktop/internal/syso` at each build. The icon must have the number 3, where Wails looks for it.
- Without WebView2, Wails shows an empty window. So the app looks for it first, and says in a message box what to do.
- WebView2 keeps its files in `%LocalAppData%\Rootcellar\WebView2`.
- For notifications, Wails writes the path of the program in the person's part of the registry, each time that it starts.
- Each notification is a new one. On a Mac, it takes the place of the last.

## One at a time

A second start shows the window of the first and ends. Wails sends the arguments and the folder of the second to the first, which uses neither.

## Licences

Rootcellar is under MPL-2.0. These are in the finished programs, and all may be distributed with it. `go list -deps` with the right `GOOS` gives the list.

| Module | Licence | In |
| --- | --- | --- |
| Go's own library, `golang.org/x/*` | BSD, 3 clauses | Both |
| `wailsapp/wails/v3` | MIT | Both |
| Its `webviewloader` | ISC | Windows |
| Its `go-common-file-dialog` | MIT | Windows |
| Its `w32`, from the projects W32 and Winc | Names their authors, without a licence text in Wails. To be looked up before the release | Windows |
| `go.yaml.in/yaml/v3` | MIT and Apache-2.0 | Both, as in `rootcellar` |
| `filippo.io/age`, `filippo.io/hpke` | BSD, 3 clauses | Both, as in `rootcellar` |
| `ebitengine/purego` | Apache-2.0 | Mac |
| `go-ole/go-ole` | MIT | Windows |
| `go-toast/v2` | Unlicense or MIT | Windows |

`tc-hib/winres` and what it needs are only used while building.

**Notices:** nearly all of them ask that their text goes with the program. Nothing does that yet, and it must be there before the first release that is not for testing:

- CI collects the licence files of the modules that are linked in, with those inside Wails, into `THIRD-PARTY-NOTICES.txt`. It fails if a module has none, or if one is new with a licence that is not in the table.
- The file goes in `Contents/Resources` on a Mac and beside the program on Windows, and the page about the app shows it. It also covers restic, which comes with Rootcellar.
