# Design for version 1

Rootcellar takes encrypted backups of chosen folders on macOS, Windows and Linux to a Hetzner Storage Box. It looks after itself and only writes when something needs action. This is the English version of the design approved on 2026-12-27; points changed by later testing are marked **Changed**.

## Scope

**In version 1:** several folders with their own schedules, global and per-folder excludes, retention, background operation, SFTP, a bucket (S3) or a mounted folder or network share as target, restore of files and folders, and mail on failure.

**On Linux,** there is only the command line and the background job. The desktop app comes later.

**The first setup** is made in the app or with the command line, or comes from a file that somebody has prepared.

**Not in version 1:** mobile, central control of several machines, restore of a whole operating system, and readable files directly on the target.

## Structure

A Go service runs everything and calls restic.

| Part | Job | macOS | Windows |
| --- | --- | --- | --- |
| Background service | Schedule, backup, cleanup, mail | LaunchAgent for the user, with Full Disk Access if the person gives it | Windows service with administrator rights, so VSS can read open files |
| Tray icon | Shows status, opens the window | Menu bar | Taskbar |
| App window (Wails) | How the backups are, folders, excludes, old backups, restore, and the first start, with a prepared file or without | System WebKit | System WebView2 |
| Secrets | Repository key, mail password | Keychain | Encrypted for the service |
| restic | The backup itself | Pinned version, which the first setup downloads and checks | The same |

- **Changed: how the app talks to the service.** Through the files in the data folder, as the commands do, and not through a socket or a named pipe: the service writes its state, its progress and a lock, and reads the configuration and the requests for a backup. That works between a person and the service on Windows too, needs nothing new that is open, and the app and `rootcellar status` cannot disagree. Who can use the data folder can use the app. There is no web server or open port. The app starts and stops the service through the system, as the commands do.
- **The app has no backup logic.** The command and the window use the same code, `cli.App` in `internal/cli`.
- **The bundle on a Mac:** `Rootcellar.app` has the window, `rootcellar-app`, and the command, `rootcellar`, which launchd runs. Both are signed as `dk.rootcellar.app`, so macOS gives Full Disk Access once, to the app. `rootcellar-photos` in it reads the Photos library.
- **On Windows** the window, the command and the service are one program, so that there is one file to download, sign and update. What it is depends on how it is started. The window starts it once more as an administrator to install the service, and has no such rights itself. Linux keeps the command apart, as not every computer there has a graphical desktop.
- Closing the window does not stop backups.
- Each machine has its own sub-account and its own repository. A compromised machine cannot touch the others' backups, but identical files on two machines take up space twice.
- The server's host key is approved during setup and then pinned.
- On Windows, network targets are written as `\\server\share`, as the service cannot see the user's drive letters.
- **The home folder:** `setup` and `import` save the home folder of the person who runs them in the file `home` in the data folder, and never change one that is there. All commands read `~` from it, both in the configuration and in what a person types, as the service on Windows and an administrator who helps have other home folders. If the file is missing, as in a finished setup from before it was made, `~` is the home folder of whoever runs the command, or on Windows of the person who made the data folder. `setup` and `import` do not make the file for such a setup, as they may be run by somebody else than the person who made it. The same goes for one whose state file was damaged.
- **Shadow copies on Windows:** a backup is made from a shadow copy of the disk (VSS), so files that programs keep open are in it. There is no setting. It is used whenever the program has the rights: the service, and a command in a window that was started as an administrator. If none can be made, the backup reads the files as they are.
- **The service on Windows** has the name `Rootcellar`, runs as SYSTEM and starts a little after Windows does. `install` and `uninstall` need an administrator. The person who made the data folder can start and stop the service without one.
  - **What that person can do:** who can change the configuration can have any file on the computer backed up, and can restore it. `install` says so.
  - **Its program folder,** `C:\Program Files\Rootcellar`, can only be changed by administrators, which `install` checks. The service has its own restic there, with the cache, and never runs the restic in the data folder. `ssh.log` is in the folder `ssh` there, which only administrators can read.
  - **Only the approved setup:** `install` saves the real path of the data folder, and who made it, in `approved.json` in the program folder. When the service starts, it opens the data folder before it makes anything there. It refuses one that is now a link, belongs to somebody else, or can be changed by others than that person, administrators and SYSTEM. Why is then in `service.log` in the program folder, and `status` names that log. No mail comes, as its settings are in the data folder. While the service runs, nobody can move the data folder or make it a link. It does not follow links for its lock and log, and refuses them if they have another name elsewhere (a hard link).
  - **The target:** restic works with paths and follows links, so whoever can change a local target could make SYSTEM delete or move files elsewhere. A local target is therefore refused, unless its disk has no links (exFAT and FAT), or only administrators can change it and every folder above it can only be moved by them. A share on the same computer is refused too, and one where Windows does not tell which computer it is on. `install` checks this before it changes anything, and the service when it starts and before each run of restic, as a disk can be replaced by another. restic gets the same path that was checked. A path that Windows can read in two ways is refused: one that begins with `\\?\` or `\\.\`, or with a name that ends in a dot or a space, has a colon, or is a device such as `NUL`.
  - **The command:** `install` adds the program folder to the PATH of the computer, and `uninstall` removes that entry. Everything else in PATH stays as it is. If it cannot be changed safely, `install` says so and shows the whole path of the program.
  - **When it stops during a backup,** it interrupts restic, which removes its shadow copy and its lock at the target, and the next start goes on. Windows keeps the shadow copy of a restic that is killed, for at least a minute. When the computer is turned off, the service asks Windows for up to a minute for this. If Rootcellar itself crashes, Windows ends restic too, so that the next start does not run beside it.
  - **After a failure** it tries again every minute. Windows starts it again a minute after a crash.
  - **Network drives:** `install` refuses a drive letter that only the person sees, or that is not there, for the folders, the target and the data folder. It warns about a share, as the service opens that as the computer and not as the person, and fails if the service then cannot open it.
  - **Whose folders:** if the file `home` is missing, `install` shows the home folder of the person who made the data folder, and asks.
  - **`uninstall`** removes the service and the program folder. A program cannot remove itself while it runs, so Windows does that at the next restart if `uninstall` was run with the installed one.
- **The job on Linux** is a systemd unit named `rootcellar.service`. Everybody has their own, and that of root is one of the system.
  - **Of a user:** it has only the rights of that user, and `install` needs no administrator. Jobs of a user normally run only while that user is logged in, so `install` also turns on lingering (`loginctl enable-linger`). Where the system refuses that, the job is installed anyway, and `install` shows the command for an administrator. `uninstall` leaves lingering on, as something else may need it by then, and says how to turn it off.
  - **Of root:** it can read every file, which a server needs. `install` refuses a data folder that belongs to another user, who could otherwise make root read and change any file.
  - **The program:** a package has it in `/usr/bin`, and the job uses that one. Otherwise `install` copies it to `~/.local/bin`, or to `/usr/local/bin` for root. `uninstall` leaves it, as it can still restore.
  - **The package** starts the running jobs again after an update, and stops them when it is removed. Without the program, systemd skips the job and does not try again and again.
  - **When it stops,** systemd signals only Rootcellar, which then interrupts restic, and waits up to 45 seconds. After a failure, systemd starts it again after a minute.
  - **Without systemd,** `install` refuses, and something else must start `rootcellar run`.
  - **Secrets** are plain files that only the user can read, in the data folder. A keyring is no use for the job: servers have none, and that of a desktop is locked until the user logs in. Who can read files as the user or as root can therefore also read the keys, as with an SSH key without a passphrase.
- **Full Disk Access on a Mac:** without it, macOS keeps some files from Rootcellar, such as those of Mail, Messages and Safari, and maybe other folders, such as Documents and Desktop. Everything that it can read is still backed up, and `status --files` lists what could not be read. The service finds out by opening the folders of Mail, Messages and Safari in `~/Library`, but only those that are to be backed up. Of the exclude rules, it understands one with the full path of such a folder or of a folder above it, and not wildcards. It looks when it starts and before each backup. Only the service looks, as a command in Terminal has the access of Terminal, and `uninstall` forgets the answer. The service tells `install`, which opens System Settings, where the person goes to the page (Apple no longer supports the link to it from macOS 27.3), waits, and starts the service again, as macOS gives the access only to a program that starts. `install` succeeds also without the access, and says what is not backed up.
  - **The first backup waits for the access,** as macOS otherwise asks about one folder after the other while the person tries to turn it on. It begins when the access is there, or when a person says to go on without it: with Enter at the question of `install`, with "Back up without it" in the window, or by asking for a backup. That is remembered. If nobody answers, `status` and the window say that nothing is backed up yet, and a mail does after 15 minutes. A computer where a backup has begun before does not wait.
- **When the service cannot start the backups,** for example because its key, the approved key of the server or restic is missing, it goes on trying every minute. Nobody sees why it ends, so there is a mail after 15 minutes. If the mail password cannot be read either, that is in the log. A configuration that cannot be read has no address for the mail, so only `status` and the log tell about it. The same goes for a state file that cannot be read, as that is where the service remembers which mails it has sent.
- **The command on a Mac:** the program is inside the app, so `install` shows a line that adds the alias `rootcellar` to `~/.zshrc`. It does not change that file itself. `install` also says which version it installs and which one it replaces.
- **Changed:** the SSH private key is a file only the user (macOS) or the service (Windows) can read. On macOS, a key file that others can read is made private again.

## Backup, excludes and retention

Each folder gets its own snapshots.

```yaml
target: sftp://u12345-sub1@u12345-sub1.your-storagebox.de:23/backup
exclude: [node_modules, .DS_Store, "*.tmp"]   # every folder
retention: { keep_all: 90d, keep_monthly: 12 }
folders:
  - path: ~/Documents
    every: 4h
  - path: ~/Pictures
    every: 24h
    exclude: ["*.lrdata"]                     # only here
alert: { no_success_for: 3d, mail_to: me@example.com, smtp_host: mail.example.com }
```

- **Excludes:** global and local rules are added together. A rule cannot start with `!`, and one that leaves out everything in a folder makes its backup fail. An invalid pattern or an unknown setting is refused when the config is read, with its name.
- **Not built yet:** the app shows what a rule leaves out before it is saved (ROOT-39). Until then, it only refuses a rule that leaves out a whole folder.
- **Threads:** `threads`, 4 by default, is how many files restic reads and processor cores it uses at a time. There is no upper limit, and restic has none either, but each takes memory: see [restic-behaviour.md](restic-behaviour.md).
- **Connections:** `connections`, 4 by default, is how many SSH connections the transfers are spread over. It is about the server and the line, where `threads` is about this computer. One connection has a fixed amount of data under way, so a long delay limits it, and several do not share that limit. There is no upper limit, as only the server knows what is too many. If it gives fewer, those are used. Hetzner says "up to 10 simultaneous connections per Storage Box account", and not whether each sub-account has its own. Where computers share a limit, one that takes all connections keeps the others out until its restic ends. They see that as a lost connection and try again, at most 15 minutes later.
- **A bucket (S3):** the target is `s3:https://host/bucket/path`, as restic writes it. The access key is one secret with both parts, and restic gets it in its environment, where no other program of the same kind can change it. restic tries for 15 minutes before it tells that something is wrong, so Rootcellar asks the storage itself before each run, and has a kind of failure for a rejected key, a missing bucket and no answer. `connections` is how many transfers restic has at a time.
- **When the storage refuses to delete** because of a rule that protects the backups, the cleanup counts as done. That is a choice of the owner, and gives no mail. `status` says that old backups are kept. A rule that also covers restic's locks stops every backup, and gives a mail at once that says what it must leave out.
- **Our own SSH client:** restic starts Rootcellar itself (`sftp-link`, which no person needs) in place of `ssh`, as the `ssh` of Windows is slow; see [restic-behaviour.md](restic-behaviour.md). It speaks SFTP with restic and gives each file to the connection with the fewest open files. It opens one connection at first, another when all have a file open, and closes them when restic ends. If one is lost, or cannot be opened, the others go on, restic sends again what failed, and a new one may be tried after 5 minutes. When the last one is lost, restic stops, and the engine tries again as after any lost connection. It writes how much goes over the network, and over how many connections, to `traffic.json` for `status`, and `ssh.log` tells why there were fewer than allowed.
- **Suggested excludes:** a new configuration, from `setup` or from an import from the other system, begins with a list for its system in `internal/config/suggested.go`: caches, files that are always locked, what developer tools can fetch again, and Docker. The list is in the file with comments, so the user can change it. When a newer version suggests more, the app asks about it once, and changes nothing without a yes; see [desktop.md](desktop.md#new-suggested-excludes). There is no such question on the command line yet.
- **Nothing is left out in secret:** what is not backed up must follow from what the user sees in the configuration. The one exception is the folder with Rootcellar's own files, which holds the keys. The configuration and `status` say so, and files that cannot be read are listed in `status`. The app must show the same.
- **Files that are only in the cloud:** OneDrive, iCloud and Dropbox can show files that are not on the disk. Reading one makes the system fetch it, and all of them together can be several times larger than what is on the disk. So they are left out on Windows and macOS, and `status` and import say so. `cloud_files: true` includes them. It is one setting for all such services and folders, as restic cannot tell them apart, and the app shows it as a switch. With Rootcellar.app on a Mac, they are fetched [in portions](#files-that-are-only-in-the-cloud), and the space is freed again. In all other cases they stay on the disk, and nothing looks at how much is left. On a Mac, Rootcellar tells macOS for each backup whether restic may have files fetched, as a background job may not by itself, and a program in Terminal may. So the switch also decides when a file is moved to the cloud while the backup runs. On Windows the service cannot fetch them at all, see [restic-behaviour.md](restic-behaviour.md#in-the-background).
- **The Photos library on a Mac:** see [below](#the-photos-library). With "Optimize Mac Storage", most originals are only in iCloud, and neither a backup of the Photos folder nor `cloud_files` gets them. `status` says so until `photos` is turned on.
- **Retention:** everything for 90 days, then one snapshot a month for at least 12 months more. **Changed:** the 90 days touch up to 5 calendar months, so 17 monthly snapshots are kept in all. The 90 days count from the newest snapshot, and only months with snapshots count, so nothing expires while the machine is off, and old history thins out slowly after a long pause. It is one setting for all folders, and the app has it under Advanced in "Backup settings". Not built yet: one for a single folder (ROOT-81).
- **Deleted files:** can be restored for at least 90 days after the last backup that held them. A file created and deleted between two runs is never backed up.
- **Missed runs:** are caught up when the machine is awake and online.
- **Cleanup:** old snapshots are removed daily. Space is freed weekly, followed by a check that reads a random 5 percent of the data.
- **A folder that is removed from the configuration** gets no new backups, and those it has are kept. The retention counts from the newest backup of each folder, so they never get too old: what is within it then stays until somebody deletes it.
- **Unfinished backups:** freeing space would also remove what a backup that was cut off has uploaded. So it waits while a folder has never been backed up, or its latest attempt did not succeed, but at most 30 days after the last time, or after the first successful backup if there was none. It does not wait when the target is full. The wait gives no mail about cleanup.
- **Going on after a backup that was cut off:** restic can only reuse what is in an index, which it saves about every 10 minutes. So before the next backup, the engine lets restic index what was sent (`repair index`). A laptop that is only online for minutes at a time then still gets through a large first backup. Only the files on their way at that moment, normally at most 16 MB each, are sent again. If the indexing fails, the backup runs anyway, unless there is no connection. If it finds that files are gone or damaged, that is reported as damage.
- **Staying awake:** while restic works, and for about half an hour after a backup was cut off, the computer does not go to sleep by itself if it is plugged in. The screen can still turn off, and a person can still put the computer to sleep or close the lid. On battery nothing is changed. Windows shows it in `powercfg /requests` and macOS in `pmset -g assertions`. `keep_awake: false` turns it off, and the setting is in every new configuration. It does nothing on Linux yet.
- **Only on mains power:** backups are also made on battery, unless `on_battery: false` is in the configuration, which the app has as a switch. Then nothing starts by itself on battery, neither backups nor upkeep. What runs is stopped when two looks in a row, a minute apart, find the computer on its battery, and goes on within a minute after it is plugged in. That is no failure, so there is no mail and no wait after it. What a person has asked for is always done, also if it takes several attempts. A backup that gets too old gives the usual mail, which then begins with the advice to plug in the computer. Without a battery, or if the system does not tell, it counts as mains power. Linux tells in `/sys/class/power_supply`.
- **After a long sleep,** restic stops itself. That is retried like a lost connection: after 5 minutes, and then at most 15 minutes apart. After either, the waits start over if the backup had run for 10 minutes, not counting sleep.

## Files that are only in the cloud

With `cloud_files: true` and Rootcellar.app on a Mac, they get into the backups without room for them all (`internal/cloud`). The command without the app cannot free any space, so there restic has all of them fetched, and they stay.

- **What is missing is what restic says:** restic first backs up the folder and may not have anything fetched. What it cannot read for that reason is what the backup lacks, with the exclude rules already counted in. So local files are always backed up first.
- **Then a portion at a time:** at most about 10 GB or 5,000 files are fetched, the folder is backed up again, and the space of what is now in the backup is freed. That is repeated until nothing is missing. Each round leaves a snapshot. A file that was changed and is only in the cloud again is missing in the snapshots before it is fetched, and then counts as new. Its older version is in the older ones.
- **A file whose space was freed stays in every new snapshot.** restic takes it over from the backup before, as its size and time are the same. For that it is told to ignore the change time (`--ignore-ctime`), as macOS changes that one each time. The price: a change that keeps both the size and the time of a file is not seen in folders that are backed up like this. Programs hardly ever do that.
- **Only what Rootcellar fetched is sent away again,** and only when the newest backup has it and it was not changed since. The list is in `cloud/fetched.json` in the data folder, and is written before the files are fetched, so it survives a crash. If the service refuses, as when its app does not run or the file is still being sent, it is tried again after the next backup.
- **Free space:** nothing is fetched that would leave less than `cloud_keep_free` free, 10 GB if not set. A file that is too large for that is skipped, smaller ones are not, and `status` tells how much waits.
- **A service that fails keeps no other away:** each account in `~/Library/CloudStorage` is on its own, and iCloud is one too. If one does not answer, as when it slows down after many files, it is left alone for 1, 2, 4 and then 8 minutes, and tried with one file in between. What there is gets backed up in the meantime. After that, it is not tried again in this backup, and the others go on. A file that fails for a reason of its own is tried three times.
- **Files that could not be fetched** count as files that could not be read, with the reason. So they are in the history, and there is a mail if it lasts.
- **Other folders get their turn** after an hour, as for the photos.
- **How:** `rootcellar-photos` also has macOS fetch the files with file coordination, and frees the space with `evictUbiquitousItem`. Only that program may have files fetched, so no other part does it by accident.

## The Photos library

Off unless `photos: enabled: true` is in the configuration, where the window can set it too. It backs up all photos and videos, also what is only in iCloud, without room for them all on the Mac.

- **Reading:** `rootcellar-photos`, a small Swift program in the app, asks Photos for a list and for the files, with Apple's PhotoKit. It never changes anything. Each asset gives its original, both parts of a Live Photo, the edited version and the edits. Hidden photos are included. Shared albums are not. Whether those of an iCloud Shared Photo Library are has not been tried.
- **Staging folder:** the files are fetched in portions (`portion`) to `photos/library` in the data folder, as `2024/05/IMG_1234_1a2b3c4d.HEIC`, and restic backs up that folder as any other. Then each file is replaced with a placeholder of the same name, size and time, which takes no space. restic takes it for the unchanged file and points to the data that it has. So every snapshot has every photo fetched so far, and restore, retention, check and the trial restore work as usual.
- **A placeholder is never backed up as a photo:** it cannot be read, so if restic for any reason wants to read it, that is an error and not a file with zeros. After each backup, the snapshot is compared with the list of what it must have. One that lacks a file is removed, and the file is fetched again.
- **The only copy is not cleaned up:** if files or the list were lost on this computer, older snapshots may have photos that the newest one lacks. None of the photos' snapshots are then removed until everything is fetched again. The cleanup of other folders goes on.
- **Free space:** nothing is fetched when less than `keep_free` is free. Photos keeps its own copy of what is fetched. macOS removes those only when it finds space short, and Apple has no supported way to ask for it. On the first real Mac, 156 GB could be removed and nothing was, down to 20 GB free. With a limit of 10 GB, a library of 341 GB went through a disk that had 119 GB free, and 70 GB was free in the end. So that is the default. The disk still fills down to about the limit. What was fetched is then backed up and emptied. If that gives room for at least 1 GB more, it goes on. If not, the backup of the photos stops, `status` says that it waits, which is not a problem, and it looks again about once an hour. If that lasts for `no_success_for`, there is a mail.
- **Other folders get their turn:** the first time can take days, so the service stops after an hour, backs up what else is due, and goes on.
- **Removed photos:** stay in new backups for 30 days after they disappeared from Photos, as they do in Photos itself, and then in the older ones as long as other deleted files. An empty library is taken for a mistake and changes nothing.
- **Albums and favourites** are in `photos.json` in the backup, with the original names. A restore gives files, and does not put them back in Photos.
- **Access:** macOS asks the person once. Without an answer, or with access to some photos only, the photos are not backed up, and there is a mail at once. The service asks as Rootcellar. A command in Terminal asks as Terminal.
- **Restore:** `rootcellar restore latest photos --to ~/restored`, or `photos/2024/05` for a part.

## Recovery code and restore

No backup runs until the recovery code has been made and confirmed.

1. The app makes two keys to the repository: one for daily use, which stays on the machine, and a recovery code.
2. The code is shown once with the repository's address, ready for a password manager.
3. The user enters the code again. The app opens the repository with it to prove that it works.
4. Only then does the first backup start. The app does not store the code.

- **New machine:** the code and access to the Hetzner account are enough to get everything back. `rootcellar setup --join` gives access, and then says to restore first and start the backups afterwards.
- **Several machines in one repository:** `snapshots` marks the backups that come from another computer. When more than one computer has backups of a folder, `restore latest` restores nothing. It lists the newest from each, and the user chooses one by its ID. A restore that gives no files says so.
- **Another repository:** the state remembers the repository's ID. When setup finds another one, times, upkeep, problems and pauses are forgotten. If no ID was saved, they are kept only if this machine has snapshots there.
- **Without the app:** the code works directly in restic.
- **Lost code:** while the machine works, the app can make a new code. The old one works until the user has entered the new one, and is then revoked. If both machine and code are gone, the data is lost.
- **Everyday restore:** needs no code. Files go to a new folder by default, so nothing is overwritten.
- **In the window:** the person chooses a folder, a time and the files. The times are those when each backup began, as changes after that may be missing. [The desktop app](desktop.md) has more.
- **Trial:** every month the app restores a random file and verifies its content.

## Preparing a computer for someone else

One person can make a setup ready and hand it over as one file, which works on macOS, Windows and Linux.

1. **Prepare:** `rootcellar setup --data-dir <folder>` makes a setup for the other computer, with its own sub-account, SSH key and repository. The person who prepares confirms the recovery code and keeps it.
2. **Export:** `rootcellar export <file> --data-dir <folder>` writes the file and shows its password once. Send the password another way than the file.
3. **Import:** `rootcellar import <file>` on the other computer asks for the password, puts everything in place and proves that the backups can be opened. After that, `rootcellar run` starts them.

- **In the file:** the configuration, the SSH key, the approved host key, the daily repository key, the mail password, and which suggested excludes the person has decided about. The recovery code is not in it, and import says that the person who made the file has it.
- **Format:** JSON encrypted with [age](https://age-encryption.org) and a password that Rootcellar makes, of 80 random bits. A chosen password could be guessed, as the file may lie in a mailbox for years.
- **From the same system:** the configuration is copied as it is. A folder in the home folder must be written with `~`, as the name of the home folder differs, and export refuses it otherwise.
- **From the other system:** folders and excludes do not carry over. The whole home folder is backed up instead, as often as the most frequent folder in the original, with the suggested excludes of the new system. Target, retention and mail settings are kept. Only an SFTP target or a bucket can cross.
- **One file, one computer:** import gives the computer its own machine ID. Export asks first if the repository has backups from any computer, or the setup has made some, as two computers would then share keys. Import refuses to replace a setup that is there.
- **If the import cannot prove that it works:** without a connection, or if the server rejects the login, the setup stays in place but is not finished: importing the same file again proves it and tells how to start the backups. A configuration that was edited in the meantime is kept and used, if it has the same target. If the key does not open the backups, or they are others than the file was made for, the file is no longer valid, and import removes what it has put in place, so that a new file can be used. A setup that has made backups is kept, and `rootcellar setup --join` with the recovery code gives it a new key.
- **After the import** the prepared folder should be deleted, as it can still open the backups. With `--data-dir`, all secrets are therefore files in that folder, also on macOS, and not in the Keychain. That also keeps the keys of two setups on one computer apart.

## Failures and mail

One mail per problem, and one when it is solved. A problem that comes back is a new one.

| Event | Reaction |
| --- | --- |
| Login rejected, host key changed, target full, a folder is missing or cannot be read, wrong password, or no repository | Mail at once. `rootcellar trust-server` approves a new host key |
| macOS keeps files from Rootcellar, as it does not have Full Disk Access | `status` tells it at once, and a mail after 15 minutes, with what to do. Everything that Rootcellar can read is still backed up, but the first backup waits until a person gives the access or says to go on without it. Solved when it can open the folders at its next start or backup |
| The service cannot start the backups, for example without its key, or as the target is not safe for it | Tries every minute. Mail after 15 minutes |
| The configuration or the state file cannot be read | No mail. Only `status` and the log tell it |
| The system refuses access to a target folder on this computer | Mail at once |
| macOS does not let Rootcellar read the Photos library, which is to be backed up | Mail at once. It asks again within an hour |
| Data is damaged, found by any operation or the trial restore | Mail at once with the first few lines from restic, and cleanup is paused until the user resumes it |
| No network, a connection that was lost, or any other failure | Retry, also after a backup that a person asked for before it was due. No mail about it |
| No successful backup of a folder for `no_success_for`, or for `every` plus that time if `every` is longer | Mail with the reason |
| No successful cleanup, check or trial restore for its interval plus `no_success_for` | Mail with the reason. Cleanup that is paused or waits for an unfinished backup does not count |
| Some files could not be read | Shown in the UI. Mail if the same files fail for 3 days. If the newest backup was made without a shadow copy, there is none about files in AppData on Windows, as programs keep some locked all the time. `status` lists those too |
| Windows could not make a shadow copy | The backup is made without one, and `status` says that files that were in use may be missing, and why. No mail about it |

**After damage:** a check of 5 percent will normally miss it, so it proves nothing. While cleanup is paused, `rootcellar check` reads all the data, which can take long. `rootcellar resume-cleanup` needs such a check that found nothing and was made after the damage was found. With `--anyway` it goes on without one, after the user has typed "yes". The check does not resume cleanup by itself, and the mail says that the user started cleanup again, not that the damage is solved.

**Repository gone or target not connected:** on a local target the backups are gone if the target folder has other files in it, or if it is missing while the folder above it is there with other files. A missing or empty folder that may be a disk that is not connected, such as one in `/Volumes`, counts as no network, and so does a link to a disk that is not there. The problem closes as soon as the repository answers again.

**Progress:** `rootcellar status` shows how far a running backup is: data and files done, the total, how fast files are read and what goes over the network, both over the last minute, and, once a tenth is done, the time left at the average speed. Small files take far longer for their size than large ones, so an earlier guess would be wrong. The numbers are in `progress.json` in the data folder, which the copy that runs restic writes every 5 seconds, so that the app can use them too. They count what restic has read. After a backup that was cut off, the next one counts from the start again, and goes quickly through what was already sent.

**State:** the state file has a version number. A newer one is refused, except that `restore` and `snapshots` still work.

The mails about a missing success follow from the saved state, not from single failures, so one folder that never gets through is not hidden by others that do:

- The computer must also have run for an hour in total since the time was up. A laptop that was closed for weeks can back up before it complains, and one that is only open for minutes a day still gets the mail.
- They wait while the user knows the reason: a problem that was mailed at once is open, or another folder was mailed about while the target, the repository or the local disk had the same problem. That counts for `no_success_for` after the mail, and longer only for upkeep that still fails for the same reason. The hour then starts over.
- The engine adds up the running time and sends mail every minute, also while a backup runs.

Mail goes through ordinary SMTP with a separate account. If it cannot be sent, or a password for it is missing, the tray icon and `rootcellar status` show the failure, and the app tries again. If the problem was solved before its mail got out, `status` says that the last mail could not be sent and that none is waiting.

- **Dead or stolen machine:** it cannot send mail itself. A small separate check looks daily at the date of each machine's newest snapshot. It does not need the encryption key.
- **Stolen machine:** remove its SSH key from the server, so that it can no longer reach the backups. Do this first, as the daily key is on the machine and a new recovery code does not change that key.
- **Ransomware:** a compromised machine can destroy its own repository. Storage Box sub-accounts cannot delete the box's snapshots (tested), so automatic snapshots must be on and reach further back than it takes to notice an attack. Cloudflare R2 has neither snapshots nor versions of a file. Its bucket locks protect the backups instead, for `config`, `data/`, `keys/` and `snapshots/`, and without an end, as a lock that ends after some days leaves the oldest data open, which the newest backup needs too. The price is that nothing is cleaned up while the locks are there.

## To be tested

- [x] Can a sub-account delete the box's snapshots? No.
- [x] How many connections does a backup use? One at first and up to `connections`, for each restic process. The engine runs one restic process at a time.
- [ ] Can the separate check read every machine's folder without the main account?
- [x] Does restic work over SFTP with an SSH key from a Windows service? Yes, with our own SSH client.
- [x] Can a person who is not an administrator use the service on Windows? Yes: setup, `status`, `backup`, `restore`, `start`, `stop` and `restart`, after an administrator has run `install`. That person can change neither the program nor the service.
- [x] Does a stop during a backup on Windows leave a shadow copy? No, as restic is interrupted and not killed. See [the trial](restic-behaviour.md#in-the-background).
- [ ] What does a restart or shutdown of Windows during a backup leave behind? Windows gives a service little time then. `stop` is tested, but not this.
- [ ] Can the service on Windows open a share on another computer, and what does `install` say when it cannot?
- [ ] Does Windows remove the program at the next restart when `uninstall` was run with the installed one?
- [x] Can restic read protected folders on macOS when the service has Full Disk Access? Yes, but a program that is not signed loses the access when it is updated. See [the trial](restic-behaviour.md#in-the-background).
- [ ] Does `install` get Full Disk Access turned on as described, on a real Mac? The Macs at GitHub have System Integrity Protection off, so they refuse nothing. The tests use a folder without read permission instead.
- [x] Does a program that is signed with a Developer ID keep Full Disk Access when it is updated? Yes, on a real Mac with macOS 27.3.1, also when the window became the main program of the app.
- [x] Does macOS remove the originals that Photos has fetched for a backup when the disk gets full, and does it do so before `keep_free` is reached? Yes, with a limit of 10 GB, but not with 20 GB. With 19 GB free, 110 GB of them were still there. With the lower limit, all 341 GB was fetched on a Mac that had 119 GB free, and 70 GB was free in the end, so about 290 GB was removed. This is from one Mac.
- [x] Does macOS ask for access to Photos when the background service wants it? Yes, at once, on a real Mac. The answer survives an update, also the one that made the window the main program of the app.
- [x] Does the job on Linux start with the computer when nobody is logged in, and does a shutdown during a backup leave a lock at the target? It starts, and there is no lock left. Tested in containers with systemd, on Ubuntu 22.04 and 24.04.
- [ ] The same on a real Linux machine, over SFTP.
- [x] Is Wails 3 stable enough for the tray icon and the window on both systems? CI opens both on each change. What had to be worked around is in [The desktop app](desktop.md).
- [ ] Do notifications, the tray icon and a screen reader work as they should for a person, on a real Mac and a real Windows computer?
