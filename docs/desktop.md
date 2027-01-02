# The desktop app

`rootcellar-app` is the window and the icon in the menu bar or the notification area. It makes no backups itself: `rootcellar` does, in the background. On Windows, [both are one program](#on-windows). [The design](design.md) says what the app does for the person, and [the plan](superpowers/plans/2027-01-01-desktop-app.md) what is still to come.

The code is in `desktop/`, a Go module of its own, so that the command line and the service on a Mac and on Linux need nothing of Wails. It uses the rest of the repository through a `replace` in its `go.mod`. `go vet ./...` and `go test ./...` in the root do not see it.

## Build and test

| | Command | Needs |
| --- | --- | --- |
| Mac | `packaging/macos/build.sh 0.1.0 - /tmp/app` | A Mac with Apple's developer tools, as Wails uses cgo there |
| Windows | `packaging/windows/build.sh 0.1.0 /tmp/app` | Nothing but Go and bash. It can be built on any system |
| Tests without a window | `cd desktop && go test ./internal/... ./ui` | Any system |
| Tests with a window | `cd desktop && ROOTCELLAR_WINDOW=<the program> go test -tags production -run '^TestWindow' .` | The system that the program is for |

The command `wails3` is not used. The tag `production` must be: without it, Wails builds the window with developer tools.

`rootcellar-app --self-test <file>` opens the window, waits until the page has called Go, looks for the tray icon, tries to leave the page, and hides the window. The file must not be there before. It writes `{"window":true,"tray":true,"bridge":true}` and ends with 0. If anything fails, or after 90 seconds, it ends with 1, and `detail` in the file says why. CI runs it on both systems.

The page can also be opened in any browser, without Go: `node desktop/ui/test/server.cjs attention` shows one of the states in `desktop/ui/test/states.json`. `node --test desktop/ui/test/*.test.cjs` tests the page so, with Playwright and its Chromium, and CI does too. With `PICTURES=<folder>`, it saves how each state looks in light and dark. `docs/window.png` in the README is `ok-light.png` from there, with the invented data of `states.json`: make it again when the window looks different. Go checks that `states.json`, `setup.json`, `folders.json`, `history.json` and `restore.json` have the same fields as what the program sends. In a browser, `node desktop/ui/test/server.cjs none` goes through the pages for the first start too, with any password.

The app writes warnings and errors of its own to `app.log`, in `~/Library/Application Support/dk.rootcellar.app` on a Mac and `%LocalAppData%\Rootcellar` on Windows, as nobody sees the standard error of a program that was opened from the desktop. It begins anew at 200 kB, and the one before that is kept as `app.log.old`. It must never have a secret or a list of files in it, but a message can name the one file or folder that it is about. The background job has its own log in the data folder. The self-test writes none.

## The page and Go

- `bridge.call(name, args)` in `bridge.js` is the only way from the page to Go. It posts JSON to `/bridge`, and `desktop/internal/bridge` runs the function with that name. Only names on the list in `newShell` exist.
- Wails has a way of its own, `/wails/runtime`, with which a page can open files, read the clipboard and more. It answers 404 here, as our handler stands in front of it. So Go cannot send events to the page either: the page asks.
- A call can be 1 MiB at most, as WebView2 cuts longer ones at about 2 MB.
- All colours are at the top of `style.css`, one set for light and one for dark, and both systems have the same. They come from the icon and the front page, also for the main button, which does not follow the accent colour of the system. New parts of the page use those names and no colours of their own. The beet field at the bottom is `ground-light.svg` and `ground-dark.svg`.
- All texts of the window are in `texts.js`. Those of the tray icon, the menus and the dialogs are in Go.

## How the state is found

`cli.App` in `internal/cli` is what the window uses. `App.Overview` and the command `status` use the same functions for how Rootcellar runs, what is wrong, times and progress, so they cannot disagree.

- **Order:** `look.decide` in `app_status.go` decides what comes first: stopped, attention, unknown, working, ok. What is wrong comes before what goes on, and "ok" needs the background job, no problem, and a backup of every folder that is new enough. That is `no_success_for`, or for a folder with a longer interval that interval plus `no_success_for`, as for the mails.
- **A problem that the backup that runs now may solve** is a note and not a problem until that has ended, as in `status`.
- **Only one backup runs at a time.** `session.turns` tells `status` and the window which one it is, and which folders wait for it. One of those whose newest backup was stopped goes on when it is its turn. While photos are fetched, restic does not work, and what it said about the portion before is not shown.
- **A backup that waits for power** is no problem, and the headline stays as it is. The folder has "Waiting until this computer is plugged in" in place of the next time. The running copy looks at the power each minute and writes it in the state, so the window asks the system nothing.
- **Files that are only in the cloud:** the texts are those of `status`, with the name of the switch in place of `cloud_files`. What would surprise a person who turns it on is in `cloudWarning` in `cloud.go`, and `cloudOn` in `texts.js` says the same on the page for folders.
- **Cheap:** the page asks every 2 seconds while it can be seen, and the tray icon every 30 seconds otherwise. Each time reads a few files in the data folder. The system is asked about the background job at most every 10 seconds, or when the lock has changed, as that starts `launchctl` on a Mac. The disks with the folders and the target are only looked at when the configuration has changed, and again every 5 minutes, or 30 seconds after an error. Nobody waits more than a second for them, as they may be on a network, and the last result counts until there is a new one.
- **No secrets are read.** Whether the password for mail is missing is what the running copy has written in the lock.
- **The lock** has what the running copy found when it started: if it could open the backups and the network shares, and since when it runs. What it found is a problem until a backup has succeeded after that. No network is only a note. A backup that is not finished runs only if it began after that time, as one from before was cut off. So if the clock is set back after the start, a backup that runs is not shown before the clock has passed that time again. The lock is read before the state file.
- **A copy without a job:** if the background job was removed, or is for another setup, while its copy still runs, backups end at the next restart. That is a problem too.
- **An old answer is not shown:** the page says that it is looking when its last answer is more than 10 seconds old, as when the window is opened again or the computer has slept. The tray icon is unknown after 90 seconds without an answer, also while one is being waited for. Both go by the clock, as timers stand still while the computer sleeps.
- **The network** is shown while a backup works: how much goes over it, and over how many connections, from `traffic.json`. It is only known for a server with SFTP. The speed beside it is what restic reads from the disk, with the unchanged files, so it can be much higher.
- **The ages** in the headline and at the folders count from when a backup was done. Whether a backup is too old is decided from when it began, as what was changed after that may not be in it.
- **The commands in the texts** are written as they work on this computer. Mails and the command line say `"rootcellar check"`, and a terminal on a Mac does not know that name by itself. `App.inWindow` in `app_words.go` puts the path of the program beside the window in its place, in all that `Overview` tells and in all errors of `App`. What the window can do itself has the name of its button or page instead. A test goes through every kind of problem and the notes.
- **The versions:** `look.version` compares the version that the running copy has written in the lock with that of the command beside the window, or on Windows of this program. Both are what Go has put in the program, so the number of the app, as in 0.1.42, is not used for this. The file is read only when it has changed. If the running one is older, or too old to tell, that is a problem with the button "Update…", which is the same install as at the first start. If it is newer, or the two cannot be compared, that is a note without a button. A copy that is just starting has told nothing yet, and so nothing is said.
- **The Photos library** is a folder in the data folder to the configuration and restic, which says nothing to the person. So the program sends `photos` in place of the path, with the same lines about the photos as `status` writes, and the page calls it "Photos library". A request to back it up now has that name too. In the list of old backups, each one has the folder as `photos`, and the real path only for what Go needs. The page for folders turns it on and off and sets `portion` and `keep_free`. It shows the sizes that are in the file, also while it is off, and 10 GB for both if there are none. When it is on, the page warns that the disk fills up for a while, and does not promise that macOS makes room again. If it is turned off, the sizes stay in the file, and the backups stay until they are deleted under Advanced. `every` can only be changed in the file.
- **How long backups are kept** (`retention`) is changed under Advanced on the page for folders. If either number is lower than before, the next cleanup can delete backups, so the page says so beside the fields, and asks before it saves, with Cancel as the main button. It needs no recovery code, as the file could be changed without one too. Setting a number back later does not bring back what was deleted.
- **How long "starting" has lasted** is counted from look to look, so that time asleep does not count.
- **Files that are read all the time:** Windows does not let a file be replaced while a program reads it in the usual way, and then the service could not save its state. So what the service writes must be read with `atomicfile.Read`, which opens it in a way that allows it.
- **The tray icon** has a mark of its own shape for each level but "ok", and is pale when the state is not known. `status.IconFor` draws it from the two files in `assets/icon`.
- **Notifications** come once for each new cause, also if something else has been wrong for long. A cause that was gone for an hour is new again. There are none about what was there when the app was opened, about what happens while the person is on the pages for the first start, or about what may go away by itself, such as no network, before it has lasted too long. `alert.Issue.Waits` tells which those are.

### The history

The tab "History" shows how each backup went. Status has only what is wrong now, and its button "Show the files" opens the newest backup with files that could not be read.

- **What is kept:** the engine tells `Remember` after each backup, and `internal/runlog` adds it to `history.json` in the data folder: when it began and ended, the snapshot, how much was new, the error, and the files that could not be read, by reason. Of those, it lists 1000 for each backup, and counts the rest. The cleanup, the checks and the trial restores are not in it, and neither is a backup that Rootcellar itself stopped, as when the computer is turned off.
- **How many:** `history` in the configuration, 100 of each folder by default, with no upper limit. 0 turns it off and removes the file at the next backup. It is in every new configuration. An older one without it means 100.
- **The same failure again** is added to the one before it, if nothing else has happened to that folder in between. Otherwise a day without network would push out everything else.
- **From before there was a history,** or when it is turned off, `App.History` takes the newest good backup of each folder from the state. It has no reasons and no amounts.
- **Cheap:** the page asks for the list when the tab is opened, and after that when the state shows a change, which it does once a minute as it tells the age of the last backup. The files of a backup are only sent when its details are opened.
- **A damaged file** is begun anew at the next backup, as no backup depends on it. One from a newer version is left alone.

### Codes

The texts from Go are in English. So that the window can have them in another language later, `headlineCode` and the `code` of each problem and note say in a word or two what the text does. They must never change their meaning. A language that lacks one shows the English text.

| Code | Where |
|---|---|
| `last-backup`, `all-backed-up` | Headline of "ok" |
| `backing-up`, `starting`, `soon`, `photos-wait`, `first-backup` | Headline of "working" |
| `problems` | Headline, when there is more than one. With one, it has the code of that |
| `unknown`, `none`, `unfinished` | Headline: the state is not known, nothing is set up, the setup is not finished |
| `stopped`, `missing`, `does-not-start`, `older`, `window`, `not-installed` | Problem with how Rootcellar runs |
| `settings`, `state`, `newer-version`, `refused` | Problem: a file of Rootcellar cannot be used |
| The names in `kindNames` in `internal/restic/errors.go`, such as `auth-rejected` | Problem with a backup or the target |
| `files`, `overdue`, `share`, `clock`, `mail`, `mail-password` | Other problems |
| `older-version` | Problem: the background job is an older version than this one |
| `photos-incomplete`, `photos-refused` | Problem: not all photos are in the backup yet, or macOS does not let Rootcellar read them |
| `forget-`, `prune-`, `check-` or `trial-`, followed by a name in `kindNames` or `overdue` | Problem with the upkeep |
| `before-` followed by the code of a problem | Note: it was so before the backup that runs now |
| `newer-version-runs`, `other-version-runs`, `older-in-window` | Note: another version runs |
| `busy`, `job-unknown`, `started-offline`, `last-mail`, `no-mail`, `cleanup-paused`, `storage-keeps`, `cloud-files` | Other notes |

The errors of what the person asks for have a code too. Those for the first start:

| Code | What it means for the page |
|---|---|
| `wrong-password` | The page stays, with the password marked |
| `not-a-setup`, `no-file` | Another file is needed, so it goes back to that page |
| `other-setup`, `running` | This computer has a setup already. Nothing was changed |
| `not-reachable` | The setup is in place, but the backups could not be opened. The same can be tried again |
| `cancelled` | The person has cancelled, or said no to Windows |
| `newer-installed` | A newer version is installed. Nothing was changed, and the page asks which one to use |
| `busy`, `window`, `not-set-up`, `no-program`, `does-not-start`, `other` | The text says it all |

Those for a setup without a file, beside `cancelled`, `not-reachable`, `running`, `busy` and `other`:

| Code | What it means for the page |
|---|---|
| `bad-place` | The place cannot be used. The page stays, with what was typed |
| `bad-mail` | The settings for mail cannot be used as they are typed, or the password is missing. Nothing was saved |
| `mail-failed` | The test mail was not sent. The text has what the mail server said |
| `no-place`, `not-approved` | A step before this one is missing |
| `access-key`, `no-bucket` | The storage does not accept the access key, or has no such bucket. The same can be tried again, or the place changed |
| `key-rejected` | The server does not know the key of this computer yet, so the page for that is next |
| `wrong-password` | The Storage Box does not take the password. The page stays |
| `has-backups` | There are backups that this computer has no key to. Nothing was made |
| `wrong-code` | What was typed is not the recovery code. The page stays |

Those for folders and exclude rules:

| Code | What it means for the page |
|---|---|
| `changed` | The file was changed after the page read it. Nothing was saved, and the page can be opened again |
| `by-hand` | The file is written in a way that cannot be changed safely. The text has the line |
| `refused`, `bad-rule`, `there`, `outside` | The setting, the rule or the folder cannot be used. The text says why |
| `not-used`, `not-started`, `not-resumed` | The change is saved, but Rootcellar could not use it, did not start again, or does not go on with the backup that was stopped |
| `not-set-up`, `settings`, `busy`, `other` | The text says it all |

`not-there` from `historyOf` means that a backup is no longer in the history.

Those for deleting old backups, beside those for reading them below. Nothing was deleted, unless the text says that some may be:

| Code | What it means for the page |
|---|---|
| `wrong-code` | What was typed is not the recovery code. The page stays, with the keyboard in the field |
| `locked` | Something else uses the backups, such as a backup that runs. The same can be tried again |
| `in-use` | The folder is backed up again, so its backups are kept |
| `kept` | The storage has a rule against deletion |
| `shared` | A backup has more than one folder, which only another program makes |

Those for old backups and restoring files:

| Code | What it means for the page |
|---|---|
| `damaged` | The backup is damaged. What could not be restored is in the answer, if it is known. Only another backup can help |
| `partly` | Some of it could not be restored, for another reason. The same can be tried again |
| `cleanup` | Data was missing, and there was no lock to keep a cleanup from removing it. A cleanup may be the reason, but so may damage, which cannot be told apart then, and the text says "perhaps". The same can be tried again later, or another backup |
| `disk-full` | The disk got full on the way. What is there may be wrong |
| `cancelled` | The person has stopped it. The text says what is left on the disk |
| `no-room`, `taken`, `place` | The place cannot be used, so another one is chosen |
| `no-place` | No place was chosen, so the page asks for one again |
| `not-listed` | The page asked for something that Go has not shown. It must begin again |
| `not-there`, `not-reachable`, `no-backups`, `no-key`, `not-set-up`, `busy`, `other` | The text says it all |

`fix` of a problem names a button: `start` and `restart` do it at once, and `install`, `update` and `access` open a page. The first one stands at the top, and another one beside its problem. An error `not-started` of `restart` offers Start. With settings that cannot be used, `restart` changes nothing and ends with `not-restarted`, as the command does, since the job would otherwise end its backups.

## The first start

`desktop/ui/setup.js` has the pages, `desktop/internal/first` what they can ask Go for, and `internal/cli/app_import.go` does the work. It uses the same steps as the commands `import` and `install`: those ask and print, and the steps do not.

- **The file:** the page cannot name a file that Go then opens. Go shows the dialog of the system and keeps what was chosen, and the page gets only its name. A file that is dropped on the window is read by the page, which a browser allows for that file alone, and its content goes to Go. Go opens no path then. The content is encrypted.
- **The password** goes from the field through the bridge to Go, which opens the file with it. Neither keeps it: the page empties the field, and Go keeps what was in the file, in memory, until it is in place, the person goes back or leaves, or nobody has seen the window for 5 minutes. The field is emptied after that time too.
- **Nothing is changed** before "Use this setup". Another setup on this computer is found before that, when the file is opened.
- **The preview** waits 2 seconds for the disks. A folder whose disk does not answer, or that is on a network share, is not called missing, as that is not known.
- **Cancel** works while the file is opened, and while the setup is put in place and the backups are opened, as the same import again goes on from there. What is being installed cannot be cancelled. To quit the app cancels the first and waits for the second.
- **Closed halfway:** before the setup is in place, one begins again with the file. After that, the state says that nothing is backed up by itself, and its button goes on. It opens the backups again first, as it must be known whether another computer has backups there. The file `setup-unfinished` in the app's own folder makes the next start go on with the access and the last page. It is written before the install, as the computer can be turned off at any time, and counts only if the background job is installed. It is removed when the person has seen the last page.
- **The last page** says that the backups have started only if a backup runs or the level is `ok`. Otherwise it says that Rootcellar is starting, that not all is well, or that it is not known.
- **Another version that is installed:** an older one is replaced, and the last page tells which. For a newer one, the page asks first, with "Keep the newer one" as the main button. On a Mac, the newer app then opens, and the person goes on there. On Windows, the installed program is told to run the backups. The command `install` replaces it without a question, as before. Programs on Windows have no number, so the time of their commit is compared.
- **Backups of another computer:** the page offers to restore files first, with the pages below. They need the setup, and not the background job. After that, the person comes back here to start the backups.

### Without a file

`newsetup.js`, `first/new.go` and `app_new.go` are the same three parts for a setup that the person makes here. It is the command `setup` in steps that can each be done again.

- **The order:** the place, the server's fingerprint, the key, the folders, mail for who wants it, and the recovery code last. The setup counts from the moment the code is confirmed, so there is no state with backups and no code.
- **Another kind of place** is one more entry in `kinds` in `newsetup.js` and in `placeKinds` in `app_new.go`. Go tells the page what comes next (`next` in `cli.NewSetup`), so a kind without a server to approve needs no other change to the way through the pages.
- **The place** is written to the configuration at once. If there was none, or only the example of `setup`, a new one is made, with the whole home folder and the suggested excludes. Otherwise only `target` is changed, and the rest stays as it was written. Nothing is made at the place before the recovery code is.
- **A bucket** needs no step of its own after the place. Its access key is stored with the other secrets when the place is saved, and removed when another kind of place is chosen. The page gets the first part of the key back, but never the secret one, and empties that field when it is sent. If it is left empty, the stored one is kept.
- **A disk or a network folder** is chosen in the dialog of the system. Go remembers it, and the page cannot name one. The backups get the folder `Rootcellar` in it, unless what was chosen has backups itself. Windows is asked at once if the service may use it, by the same rules as `install`, and not first at the end.
- **The server** is asked for its key, and only the key that the person has seen can be approved. Before that, no password and no login is sent.
- **The key on a Storage Box:** Hetzner has the command `install-ssh-key` for it, on port 23. Rootcellar logs in once with the password of the account and runs it. The password is not saved, and the page empties its field after use, or after 5 minutes where nobody sees the window. For other servers, and for who prefers it, the page shows the line to add.
- **Backups that are there already:** the place is opened with the own key, or one that fits nothing. If there are backups that it does not open, the page says so, and the person can join them with their recovery code or choose another place. Nothing is ever made over them. After joining, the page about another computer comes, as with a file.
- **Closed halfway:** the first page says that the setup is not finished, and its button goes on from what is there. A code that was shown but not confirmed is replaced by a new one. After the code was confirmed, it goes on as after an import. The file `setup-unfinished.own` lets the last page know that there is no setup file to delete.
- **The code and the key** are copied by Go, from its own memory. The page can only say which of them. It can also open two pages at Hetzner and one at Cloudflare in the browser, by name and not by address.
- **Mail** is off until the person turns it on, so the step can be passed with Continue. See [Mail](#mail).

### An update

When an older version makes the backups, "Update…" opens a page of its own. It asks Go if a backup runs when the person presses the button, and then asks them first, as that backup is stopped for a moment. The install is the one above, so a newer one that is installed is not replaced without a question, and Windows asks for an administrator. After it, the job runs the new version, and a backup that was only asked for is asked for again. The pages for the first start do not follow. On a Mac, the app that was installed opens if it is not this one.

Only one app can be open, and the one that is open already takes the second start. If that is another version, the new one asks before it has a window, and offers to quit the other one (`otherversion.go`). It works with versions that are already out, as it only uses what they have:

- **Mac:** it finds the other app by its bundle ID, and asks it to quit as the Dock does. That app still asks the person if files are being restored or changes are not saved.
- **Windows:** it finds the hidden window of Wails, and sends it what Windows sends when the person logs out. That app does not ask, so the question says what is lost. `WM_CLOSE` is not used: it would destroy that window also while the app waits for something to be done.

If the person keeps the other one, or it has not ended after two minutes, it comes forward.

### New suggested excludes

A new version can suggest more exclude rules than the one that a setup was made with. Then the page in `suggestions.js` comes up in place of the state, once for each time that the app is opened, until it is answered. `App.Suggestions` in `app_suggest.go` finds the rules.

- **When:** the background job runs, there is no older version to update, and the person has not begun anything else.
- **What:** the rules in `suggested.go` that are not in the configuration and that the person has not decided about. One that could not change anything is not shown: it is about a place outside the folders, or what it names is excluded already. It is asked about when that is no longer so. One that would exclude all of a folder is not shown either.
- **What was decided** is in `offered.json` in the data folder: every suggested rule that was once in the configuration when the app looked, and every one that was on the page when it was answered. So a rule that the person removes, or says no to, is not suggested again. `setup` writes the file together with its example, and a setup file takes it along to a computer with the same system. It is not in the configuration, as a no would then start the background job again.
- **A setup from before there was such a file** is asked about all that it lacks, as nobody knows what was removed on purpose. That happens once.
- **Marked in advance** is what can be made or fetched again. What can be data of the person, as in Docker, has `data` in `suggested.go` and is not.
- **A rule that is changed in `suggested.go`** is a new one, as its text is its name.
- **If a backup runs,** it is not stopped. The new rules are used when it has ended, as with "Save and apply later".

`node desktop/ui/test/server.cjs ok suggest` shows the page in a browser.

### Installing on a Mac

- The app installs by itself, as the person has the rights that it needs.
- An app that is opened where it was downloaded runs from a folder that macOS makes up, `/private/var/folders/…/AppTranslocation/…/d/Rootcellar.app`, and that only can be read. `os.Executable` gives that path, and the bundle there is complete, so `install` copies the right one. The copy lacks the mark of a download, so macOS runs it where it is. A test in CI opens an app with the mark of a download, so that macOS does this.
- After that, the app ends, and the one in the Applications folder opens and goes on. If the person may not write to `/Applications`, it is the one in `~/Applications`. The pages about the access and the end show its path, and that of another copy, which does not make the backups.
- **Full Disk Access:** only the background job can tell if it has it, and it must be started again to get it. The app starts it again when the person comes back from System Settings, and once by itself when it sees that it can read the protected folders, which it asks every 3 seconds and when it starts. macOS may quit the app and open it again when the access is given, and the last point is for that. It does not open an app that says that it must wait. So when the app is to end, it stops and starts the job to the end, but does not wait for what the job finds.
- **The first backup waits for the access,** as macOS would otherwise ask about one folder after the other while the person is in System Settings, and restic would keep the job from ending at once. `engine.AwaitsAccess` decides it. "Back up without it" on the page, a backup that a person asks for, and Enter at the question of `install` end the wait. A computer where a backup has begun before does not wait. The state says that it waits, and there is a mail after 15 minutes.

### Installing on Windows

`rootcellar.exe install` needs an administrator. The app starts itself once more with that, by its full path, with `ShellExecuteEx` and the verb `runas`, without a window, and waits for it. `internal/elevate` does that. It keeps the program open until the end, so that nobody can put another one in its place after the person has said yes. One that was swapped before the question is not seen. Before Windows asks the person, the app has checked all that needs no rights.

- Whoever gives the password may be another person, with another home folder. The import has saved the right one. With the flag `--report`, which only the app uses, `install` asks nothing, and ends with an error if it would have to.
- **How it went:** the exit code is 0, or the program writes why it failed to `%ProgramFiles%\Rootcellar\last-install.json`. Only administrators can write in that folder, so nobody can put a link there that makes the program write somewhere else, or show a text of their own in the window. Everybody can read it. The app gives the program a random number, and reads only a file with that number, as one from before may be there. The path of the file is never on the command line.
- If the program cannot write it, the app tells the exit code and the command to see why.
- After a failure, the folder may be there with only that file. The next install or uninstall takes care of it.
- The app itself waits until the job runs, which needs no rights.
- What the app starts has no console, and restic is started so that Windows does not show one.

### Quit

While files are restored, Quit in the menu of the icon and in the menu of the app asks first, as that stops the restore, and says that the files that are left cannot be trusted. On a Mac, the Dock and a logout ask too. Windows does not wait for an answer when the person logs out. The restore is stopped only when the app really ends. Then restic gets what is left of 4 seconds to remove its lock, and at least 1.

Changes to the folders that are not saved are asked about too. The page tells Go when it has some. On a Mac, the Dock and a logout ask as well, and a logout is called off by that, as in other programs. Windows does not wait for an answer when the person logs out, so they are lost then. To close the window only hides it, and the changes are there when it is opened again.

Each way to quit asks `quit.Gate`: the icon, the menu, the Dock, and the system when the person logs out. If Rootcellar is just being installed, or stopped and started again, the app waits for that, so that the backups are not left stopped. It waits 3 seconds without a word, then shows a text, and quits by itself when it is done or after a minute. On a Mac, a logout is then called off, and the person must log out again. Windows ends the app after about 5 seconds.

## Folders and exclude rules

`desktop/ui/folders.js` has the page, `desktop/internal/folders` what it can ask Go for, and `internal/cli/app_folders.go` does the work.

- **Only the difference:** the page keeps what the person does, and sends what to add, remove and change when they press Save. Folders and rules are named as they are written in the file.
- **The file belongs to the person,** so `config.Edit` changes only the lines that it must, and every other byte stays. It finds them with the positions that the YAML parser gives, and after each step compares what the file means with what was asked for. If it is not the same, or the style of the file is one that it cannot change, it refuses with the line (`config.ByHandError`). A comment above something that is removed stays, as it may be about more than that, and so does one below a rule. One below a folder that is further in than its dash goes with the folder, and so does a comment inside it. In a list in brackets over several lines, a comment behind an item may end up behind another one. What the app adds to a list with comments gets the heading `# Added in the app.`, which goes with the last rule below it.
- **Changed since it was read:** the version is a fingerprint of the bytes that the page was made from. `SaveFolders` refuses if the file has another one.
- **The same checks as the commands:** the result is read as `rootcellar` does it, with the overlap of folders and, on Windows, the drive letters. Only then does it replace the file, by `atomicfile.Replace`, which keeps the rights of the file, and a link to it.
- **New folders** come only from the dialog of the system. Go remembers what was chosen there, and refuses to save another one, as the background job on Windows can read more than the person.
- **Now or later:** the background job reads the file only when it starts, so the app starts it again. If a backup runs, the page asks first. Started again now, that backup is stopped and asked for again. Later, the app looks every 5 seconds, and starts Rootcellar again when the backup that ran has ended. A backup that has begun just after that is stopped and goes on. Until then, the state says that the changes are not used yet, with a button, and there is no notification about it. Only the app that is open does that, so it does not renew itself meanwhile, and after Quit the button is needed. If Rootcellar does not run, the change is used when it starts. If it is not installed for this setup, the page says so.
- **A folder that is removed** keeps its backups, and they never get too old, as restic counts from the newest one of each folder. [The design](design.md) has more.
- **A folder within another one:** Go tells if it is, and if the other one leaves it out, with the folders and rules as they are on the page. The page asks again after each change, and says nothing that it has no answer for.
- **Links:** restic reads a folder that is a link where it leads to, and compares a rule with that path. So a file or folder that is chosen, and a full path that is typed, becomes a rule with the path that restic sees, and one for each folder if they differ. A link inside a folder is left out as the link that it is.
- **What is not seen here:** the page does not show what a rule leaves out before it is saved. That is ROOT-39. It refuses only a rule that leaves out a whole folder.

### Mail

`mail.js` has the fields for both the first setup and the page for the settings, and `app_mail.go` is behind them.

- **Turned on,** it writes `mail_to`, `smtp_host` and what else is filled in under `alert`. **Turned off,** it removes those and the password. `no_success_for` stays as it is.
- **The password** is stored with the other secrets and never in the configuration. The page is not told if there is one. Without a new one, the old one is kept, but only for the same server and user. So a password is never sent to another server than the one it was typed for.
- **If the settings cannot be saved,** the password is put back as it was.
- **The test mail** uses what is on the page, and saves nothing.
- **What the address tells:** for Gmail and iCloud, the page fills in the server and says that an app password is needed. Outlook.com takes no passwords from programs, so it says that another account must send. What the person has typed is not replaced.

## Old backups, and restoring files

`desktop/ui/restore.js` has the pages, `desktop/internal/getback` what they can ask Go for, and `internal/cli/app_restore.go` does the work. The steps are: which folder, which backup, what of it, where to, and how it went.

- **The page names no place.** Go suggests a new folder on the Desktop, or makes one in the folder that the person chooses in the dialog of the system. Both are called such as "Files from 30 December 2026", by the day of the backup, and "(2)" if that is taken. `restorePlace` tells the page where, and `restore` has no argument for it. Only Go opens the folder afterwards.
- **Only what was shown:** `App.List` and `App.Restore` refuse a backup or a path that Go has not listed since the pages were opened. What is listed is kept in memory until the person leaves, so that going back costs nothing.
- **Nothing is overwritten:** it is always a folder that was not there, as the command demands. If it has come meanwhile, nothing is restored.
- **"(not finished)"** ends the name of the folder until restic has checked all in it. So also after a crash or a power cut, the folder tells by itself that its files cannot be trusted. After an error, a stop or a full disk, it keeps that name. `paths.MoveNew` gives it the final name, and never replaces anything: if that name is taken by then, it gets a number. If the name cannot be changed, the page says so.
- **No lock of ours:** nothing here takes the lock of the background job. restic has its own, with which it can read while a backup runs. If a cleanup has the backups locked, or the target is full or lets this person write nothing, the app reads without it. A target that did not answer is no reason for that. Without a lock, a cleanup can remove what is being read, so data that is missing then is not called damage, also if it is. The text says that a cleanup is perhaps the reason. Data that is there and wrong is called damage. The command `restore` goes on without a lock only during a cleanup.
- **With the person's own rights:** nothing asks for an administrator, also on Windows.
- **Very many files:** the page gets 200 at a time, and Go searches by name in the folder that is shown. There is no search in all of a backup.
- **Room:** restic adds up the size first, which reads only the folders. If that is more than what is free, nothing begins. If it cannot be told, the page says so, and what happens when the disk gets full.
- **A restore goes on by itself** in Go, and the page asks every second how it goes. So it goes on when the window is hidden, and is found again. There is a notification at the end if the window is not in front. The computer is kept awake meanwhile.
- **Stopped or cut off:** restic makes each file as large as it will be before it fills it, so files that are left can have the right size and wrong content. The text says not to trust them. A new restore starts from the beginning, in another folder.
- **"Your files are restored"** is said only if restic has checked each file and reported nothing. Otherwise what failed is listed. restic names only the folder if the list of what is in it is lost, so the text says that all in it may be missing, and never how many files. "All other files are there" is said only if restic has come to its end: exit code 1 after a summary. A file of which only the rights or the time could not be set is in the list too, as restic does not check the content after any error.
- **What a backup lacks:** files that were excluded, only in the cloud or could not be read. The pages say so, and never how the folder itself was. Which rules there were at that time is not known.
- **Times** are written by the page itself, in the time of the computer, as it says "today" and "yesterday". When it is seen the day after, it writes only these again.
- On a Mac, macOS can ask if Rootcellar may use the Desktop. `Info.plist` has the reason that it shows.

## Deleting old backups

The backups that are no longer configured never get too old, so only a person can delete them. `internal/cli/app_delete.go` does the work, and the pages are in `restore.js`, as they look the same. Nothing else deletes backups when a person asks for it.

- **Not by accident:** the way there is under "Advanced" at the end of the page for folders. A folder that is still backed up is shown, but cannot be chosen. All backups of one folder go at once, and no other ones.
- **The recovery code** is asked for each time. Go opens the repository with it, and looks that it is the key of a recovery code and not the daily one, before anything is deleted. It is not kept.
- **What that protects against:** accidents, and somebody else at the computer. It does not stop harmful software, as the daily key on this computer can delete backups by itself. For that, there are the snapshots of the Storage Box; see [the design](design.md).
- **Only what was shown:** `App.DeleteBackups` deletes the snapshots that `App.OldBackups` has listed, by their full IDs. It reads the configuration again first. If some snapshots cannot be read, nothing is deleted, as that may be damage.
- **Another computer** with the same repository has its backups in the list too. Rootcellar cannot tell if that one is still in use, so the page warns.
- **While a backup runs**, restic has the repository locked, and the page says so. Nothing is deleted while files are restored either, as that may go on without a lock.
- **The state** has when each folder was last backed up. Only the background job may change that, so the app leaves it a request, `request-forget-` and a hash of the path. Without it, a folder that is added again would wait until it is due after a backup that is gone.
- **The space** is freed by the next prune, which is weekly, and not while the cleanup is paused.

## The size of the window

The window is 920 x 800 points at first, so that two folders and a backup that runs can be seen without scrolling. If the screen has no room for that, as with 1080 pixels at 150 % on Windows, `fit` makes it smaller before it is shown, with 40 points of the screen free in all.

## What the window may do

- **Nothing from elsewhere:** the Content-Security-Policy allows only the files in the program. It does not stop the window itself from going to another page, and Wails has no setting for that. On a Mac we add the missing method to the class of Wails that decides it, and the program logs an error if Wails has changed so that this fails. On Windows, WebView2 is started so that it finds no other computer and uses no proxy. A company's policy for Edge can still set a proxy. On both, the window goes back if it ever shows another page. The self-test tries it.
- **The link to rootcellar.dk** at the bottom is opened by Go, in the browser of the person. The address is a constant there, and the page only asks for it, so it cannot have another one opened. The window itself loads nothing from the website.
- **No permissions:** camera, microphone, location, notifications and clipboard are refused. On Windows, Wails allows all of them if none is named.
- **No Reload, no developer tools:** the context menu is off, and so is the menu bar of Wails on a Mac, which has Reload and a link to Wails.
- **No updater:** Wails has one that replaces files when the variable `WAILS_UPDATER_HELPER` is `1`, also in a program that does not use it. `application.New` looks at it first of all. Another program could start the app that way, and use the access to files that macOS has given it. So `main` begins with `forgetOrders`, which removes all variables that begin with `WAILS_`, and also `WEBVIEW2_`, as they can make WebView2 open a port. A test starts the app with the variables of the updater and two files. Look for `os.Getenv` in Wails at each new version.
- **One entitlement:** the window needs none for itself, also with the hardened runtime, as the web page runs in processes of Apple, which have their own. But `packaging/macos/build.sh` gives all three programs the one for the Photos library, as macOS looks at the program that started `rootcellar-photos`. It gives no access: it only lets macOS ask the person.

## On a Mac

- The bundle has two programs. `rootcellar-app` is the one that opens, and `rootcellar` is the command that launchd runs. Both are signed as `dk.rootcellar.app`, so they have the same designated requirement.
- **Full Disk Access:** macOS takes `rootcellar` for the app around it. This was tried in CI on macOS 26, with a small app whose second program was started by launchd: the log of `tccd` names the app as the one that asks. The trial asked for another access than Full Disk Access, and GitHub's Macs refuse nothing, so it must still be seen on a real Mac.
- The icon is in the Dock only while the window is open. `dock.ShowAppIcon` waits for the main thread, so it must not be called on it.
- The icon in the menu bar cannot have a tooltip in Wails.
- macOS asks the person about notifications the first time one is sent.
- Wails tells the linker that the program is for macOS 10.13. `build.sh` corrects it to 13, and CI checks it.
- An app that is open goes on when `install` replaces it. It looks every 10 seconds if it was replaced, and when the window is hidden, it ends and starts the new one with `--hidden`. It waits with that while files are restored, while the page has changes that are not saved, and while changes wait for the end of a backup.

## On Windows

- **One program:** `rootcellar-windows-amd64.exe` is the window, the command and the service, and `install` copies it to `rootcellar.exe`. `internal/command` is the command, which `cmd/rootcellar` also is on the other systems. `runCommand` in `command_windows.go` decides first of all in `main`: it is the command if Windows runs it as the service, if it is started in a shell, or if its arguments name a command. Otherwise it is the window, also with arguments that it does not know, as Windows adds some when a notification is clicked.
- **The console:** it is a program for the console, as shells only wait for those. Its manifest has the [policy](https://learn.microsoft.com/windows/console/console-allocation-policy) `detached`, so Windows opens no console for it when it is opened from the desktop. Windows knows that from Windows 11 24H2. Before that, a console shows for a moment, until the program lets go of it.
- **DLLs:** Wails loads `uxtheme.dll` before `main` begins, and Windows would look for it beside the program first. As the program is run as an administrator from the folder for downloads, `internal/systemdlls` sees to it that DLLs only come from the folder of Windows. It must be initialised before Wails, and says how.
- **Wails in the service:** the code is in the program, but only what packages do when they are initialised is run. That binds the first goroutine to its thread, so the command runs in another.
- **The version** that the service and the window compare is that of the module `desktop`, and for the two programs from before it was that of the root. Both are made from the time of the commit. With a tag for a release, both modules must have one, as `v1.0.0` and `desktop/v1.0.0`.
- The program is built without cgo. Its icon, version and manifest are made by `desktop/internal/syso` at each build. The icon must have the number 3, where Wails looks for it.
- Without WebView2, Wails shows an empty window. So the app looks for it first, and says in a message box what to do.
- WebView2 keeps its files in `%LocalAppData%\Rootcellar\WebView2`.
- For notifications, Wails writes the path of the program in the person's part of the registry, each time that it starts.
- Each notification is a new one. On a Mac, it takes the place of the last.

## One at a time

A second start shows the window of the first and ends. Wails sends the arguments and the folder of the second to the first, which uses neither.

## Licences

Rootcellar is under MPL-2.0. These are in the finished programs. Those with a licence here may be distributed with it. For `w32`, that is still to be looked up. `go list -deps` with the right `GOOS` gives the list.

| Module | Licence | In |
| --- | --- | --- |
| Go's own library, `golang.org/x/*` | BSD, 3 clauses | Both |
| `wailsapp/wails/v3` | MIT | Both |
| Its `webviewloader` | ISC | Windows |
| Its `go-common-file-dialog` | MIT | Windows |
| Its `w32`, from the projects W32, Winc and clipboard | Names their authors, without a licence text in Wails. To be looked up before the first release that is not for testing | Windows |
| Its `ringqueue`, and parts of `nanoid`, `is-callable` and htmx in the JavaScript of Wails, which our page does not use | MIT, and BSD with 2 clauses | Both |
| `go.yaml.in/yaml/v3` | MIT and Apache-2.0 | Both, as in `rootcellar` |
| `filippo.io/age`, `filippo.io/hpke` | BSD, 3 clauses | Both, as in `rootcellar` |
| `ebitengine/purego` | Apache-2.0 | Mac |
| `go-ole/go-ole` | MIT | Windows |
| `go-toast/v2` | Unlicense or MIT | Windows |

`tc-hib/winres` and what it needs are only used while building.

**Notices:** nearly all of them ask that their text goes with the program. `desktop/internal/notices/THIRD-PARTY-NOTICES.txt` has them, for the window and the command on all systems.

- **The test makes the file:** `go test ./internal/notices` in `desktop` asks Go which packages are linked in, and collects the licence files of each, with those inside Wails, and the notices in the source files that name somebody else. It fails if the file is out of date, if a package has no licence or one of a kind that is not known there, and if a source file names somebody whose licence is not there. After a change, `go test ./internal/notices -update` writes the file again. Look at what is new, and add it to the table.
- **Where it is:** in the program itself, where "Licences" at the bottom of the window shows it, in `Contents/Resources` on a Mac, and as a file of its own on the release, as the programs for Windows are single files.
- **restic** is not in it, as Rootcellar does not come with it: the first setup gets it from its makers.
