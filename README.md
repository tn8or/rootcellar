# Rootcellar

Cross-platform backup client for Windows and macOS, and from the command line on Linux.

Rootcellar takes encrypted backups of the folders you choose to a Hetzner Storage Box, another SFTP server, cloud storage with S3 such as Cloudflare R2, or a mounted folder. It runs in the background and only writes to you when something needs your attention. [restic](https://restic.net) does the encryption, deduplication and snapshots, so you can always get your files back without Rootcellar.

![The window of Rootcellar, with three folders that are all backed up](docs/window.png)

**Status:** early. Keep another backup too, until you have seen it restore your own files. It works from the command line and in the background on Windows, macOS and Linux. On Windows and macOS, a window shows how your backups are, changes what is backed up, and restores files. It also makes the first setup, or takes it from a file that somebody has prepared for you.

- [Design for version 1](docs/design.md)
- [The desktop app](docs/desktop.md)
- [Plan for stage 1: the backup engine](docs/superpowers/plans/2026-12-27-backup-engine.md)
- [How restic behaves: test results](docs/restic-behaviour.md)
- [Releases and version numbers](docs/releasing.md)
- [The website, rootcellar.dk](site/README.md)

## Malware: the storage must keep a history

Rootcellar makes backups and tests them: every month it restores a random file and checks it. That helps when a disk dies, a computer is lost, or you delete the wrong file. It is not enough against malware. Harmful software on the computer can use the same login as Rootcellar, and delete or damage the backups.

So if you want protection against that, choose storage that keeps a history of its own, which the computer cannot delete:

- **Hetzner Storage Box:** turn on automatic snapshots, and give the computer a sub-account. We have tested that a sub-account cannot delete the snapshots. Let them reach further back than it may take you to notice an attack.
- **Cloudflare R2:** it has no snapshots and no versions of files, but [bucket locks](#cloud-storage-s3).
- **Another server or a network drive:** snapshots that only an administrator of the server can delete.
- **A disk that is always connected** gives no protection against this.

## Try it

Download [the newest release](https://github.com/tn8or/rootcellar/releases/latest).

- Windows: see [Windows](#windows) below.
- Linux: see [Linux](#linux) below.
- Mac, in Terminal. For a Mac with an Intel processor, write `amd64` instead of `arm64`:

  ```sh
  curl -fL -o rootcellar https://github.com/tn8or/rootcellar/releases/latest/download/rootcellar-darwin-arm64
  chmod +x rootcellar
  ```

  If you download it with a browser instead, macOS blocks it until you run `xattr -d com.apple.quarantine` on the file.

The newest version from `main` is on [the release `dev`](https://github.com/tn8or/rootcellar/releases/tag/dev), for testing. Every pull request also has program files, under "Artifacts" on the page of its CI run. To build it yourself, you need [Go](https://go.dev) 1.27: `go build ./cmd/rootcellar`.


```sh
./rootcellar setup      # the first time, writes an example configuration and says where
./rootcellar setup      # when you have filled it in; downloads restic and makes your recovery code
./rootcellar backup
./rootcellar status
./rootcellar restore latest ~/Documents/letter.txt --to ~/restored
./rootcellar run        # backs up as the configuration says, until you stop it
```

`rootcellar help` lists all commands. With `--data-dir <folder>`, everything stays in that folder, including the keys, which are otherwise in the Keychain on macOS.

### The Mac app

For macOS 13 or newer, there is also a signed app, for both kinds of Mac. With [Homebrew](https://brew.sh), this installs it, and makes the command `rootcellar` known in Terminal:

```sh
brew install --cask tn8or/tap/rootcellar
```

If you have the app already, add `--force`, and Homebrew takes it over. Or download [Rootcellar-mac.zip](https://github.com/tn8or/rootcellar/releases/latest/download/Rootcellar-mac.zip), unpack it and open it. Its icon is in the menu bar.

- **With a setup file** that somebody has [prepared for you](#prepare-a-computer-for-someone-else): choose "Use a setup file". The app asks for the password of the file, installs itself and starts the backups.
- **Without one:** choose "Set up this computer". The app asks where the backups go, lets this computer log in there, and gives you a [recovery code](#the-first-setup-in-the-app) to keep. Or use the program inside the app, in Terminal, as `./rootcellar` above, and then `install`.

Closing the window or quitting the app does not stop the backups. With Homebrew, `brew upgrade` updates the app, also in the background. Otherwise, download the new app and open it. If the old one is still open, the new one offers to quit it. Then it says that an older version makes your backups, and "Update…" takes care of it. You can also quit the app from its icon in the menu bar, drag the new one to Applications in place of it, and open it there. The backups go on with the old version until you press "Update…", or "Start" if Rootcellar is stopped.

The rest of this section is for the command line. To see what it can do:

```sh
~/Downloads/Rootcellar.app/Contents/MacOS/rootcellar help
```

When you have made the setup with `setup`, as above, `install` makes the app run in the background. It then also starts when you log in:

```sh
~/Downloads/Rootcellar.app/Contents/MacOS/rootcellar install
```

This copies the app to `/Applications`, or to `Applications` in your home folder if you may not write there, and says where. You can then delete the downloaded one, and use the installed app from then on. Terminal does not know the command `rootcellar` yet. Paste this line once, which `install` shows with the right path:

```sh
echo 'alias rootcellar=/Applications/Rootcellar.app/Contents/MacOS/rootcellar' >> ~/.zshrc
```

After that, open a new Terminal window:

```sh
rootcellar status      # when each folder was backed up, and what is wrong
rootcellar stop        # until you log in again, or start it
rootcellar start
rootcellar restart     # after you change the configuration
rootcellar uninstall   # no longer runs in the background
```

macOS keeps some files from all programs, such as those of Mail, Messages and Safari, until you give a program Full Disk Access. Other folders, such as Documents and Desktop, may be kept from it too. If Rootcellar needs the access for the folders you back up, `install` opens System Settings. Go to Privacy & Security, Full Disk Access, if that page is not open already, which it is not from macOS 27.3. Turn on Rootcellar there, and press Enter in Terminal. If Rootcellar is not in the list, click + and choose the installed app. macOS 27.3 warns, and suggests to choose folders instead. Choose Bypass System Protections, as Rootcellar otherwise cannot back up everything you chose. Afterwards, Files & Folders shows a red mark at Rootcellar. macOS 27.3 does that for every app with Full Disk Access, and it is no error. `install` then starts Rootcellar again, as macOS gives the access only to a program that starts, and tells if it worked.

On a new computer, the first backup waits for the access, as macOS would otherwise ask about one folder after the other. Press Enter without turning it on to back up without it. If nobody answered at the question, `rootcellar backup` does the same.

Without the access, everything that Rootcellar can read is still backed up. `status` tells about the problem at once, and a mail does after 15 minutes. After a backup, `rootcellar status --files` lists what could not be read. Some files of macOS stay closed to every program, also with the access. A new configuration leaves out those that are known, and you can see and change that under `exclude`. To turn the access on later, do the same in System Settings, and run `rootcellar restart`. If you can do without the files of Mail, Messages and Safari, add `~/Library/Mail`, `~/Library/Messages` and `~/Library/Safari` to `exclude` in the configuration instead, and restart in the same way.

To update, delete the old download first, or the new one gets another name, such as `Rootcellar 2.app`, and it is easy to install the old one again. Then download the new app and run `install` from it. It says which version it installs, and which one that replaces. There is one background job for each user, so to change to a setup in another data folder, run `uninstall` first. `uninstall` keeps the app, the setup and the backups. When you no longer need the app, move it to the Trash. If you used `--data-dir` for the setup, add it to all these commands.

#### The Photos library

If Photos on your Mac is set to "Optimize Mac Storage", most of your originals are only in iCloud, and a backup of your folders does not have them. To back them up too, turn on "Back up the Photos library" in the app, under "Backup settings…", and press Save. Or set `enabled` under `photos` in the configuration, and add it if it is not there. It is a setting of its own, and not one of the `folders`:

```yaml
folders:
  - path: ~/Documents

photos:
  enabled: true
  portion: 10GB     # fetched before it is backed up and emptied again
  keep_free: 10GB   # nothing is fetched when less is free
```

After a change in the file, run `rootcellar restart`. macOS asks if Rootcellar may read your photos. Choose full access. Nothing in Photos or iCloud is changed. The first time can take days, and other folders are backed up in between. `status` shows how far it is. To restore, use `photos` as the folder: `rootcellar restore latest photos/2024/05 --to ~/restored`.

If you also back up your whole home folder or `~/Pictures`, add `~/Pictures/*.photoslibrary` to `exclude`. That is where Photos keeps its own files: previews, which it can make again, and copies of what is fetched, which would be read twice. It also holds keywords and the names of people, which `photos` does not get. Leave the rule out if you want a copy of those.

Photos keeps a copy of what is fetched, and macOS removes it only when it finds space short. On the Mac where we tried it, nothing was removed at 20 GB free. With a limit of 10 GB, a library of 341 GB went through a disk with 119 GB free. So expect the disk to fill up to about the limit in `keep_free`. If macOS removes too little, Rootcellar waits for more space and goes on by itself. You can set `keep_free` as low as 5GB, but a higher limit than 10GB may keep it waiting.

#### Files that are only in the cloud

iCloud, OneDrive and Dropbox can show files that are not on your Mac. They are not in the backups, and `status` says so. To back them up too, choose "Back them up too" in the app, under "Backup settings…", or set `cloud_files: true` in the configuration. Rootcellar then fetches a portion at a time, backs it up, and frees the space again. The first time can take long, and other folders are backed up in between. `status` shows how much is missing.

Nothing is fetched that would leave less than 10 GB free. To change that, add `cloud_keep_free: 20GB` to the configuration, with 5GB as the least. The apps of the services must run, as they do the fetching and may refuse to free the space otherwise.

### Windows

Rootcellar runs as a Windows service, so it makes backups from when the computer starts, also when nobody is logged in, and of files that other programs have open.

#### The window

Download [rootcellar-windows-amd64.exe](https://github.com/tn8or/rootcellar/releases/latest/download/rootcellar-windows-amd64.exe) and open it. It is all of Rootcellar for Windows: the window when you double-click it, and the [command line](#the-command-line) in PowerShell. It is not signed yet, so if Windows warns about it, choose "More info" and "Run anyway".

- **With a setup file** that somebody has [prepared for you](#prepare-a-computer-for-someone-else): choose "Use a setup file". The window asks for the password of the file, and Windows asks for an administrator once, to install the service.
- **Without one:** choose "Set up this computer". The window asks where the backups go, lets this computer log in there, and gives you a [recovery code](#the-first-setup-in-the-app) to keep. Or use the command line below.

Closing the window or quitting the app does not stop the backups. Keep the file, as it is what opens the window. Before Windows 11 24H2, a black window shows for a moment when you open it.

To update, download the new one and open it. If the old one is still open, it offers to quit that first. Then it says that an older version makes your backups, and "Update…" takes care of it. If you have `rootcellar-app-windows-amd64.exe` from before, when the window was a file of its own, delete it.

The licences of what others made are under "Licences" at the bottom of the window, and in [THIRD-PARTY-NOTICES.txt](https://github.com/tn8or/rootcellar/releases/latest/download/THIRD-PARTY-NOTICES.txt).

#### The first setup in the app

On Windows and a Mac, "Set up this computer" asks for this:

1. **Where the backups go:** a server with SFTP, such as a Hetzner Storage Box, [cloud storage](#cloud-storage-s3), or a disk or a network folder. For a Storage Box, turn on SSH and external access in Hetzner Console first.
2. **If it is the right server,** when the backups go to one: compare the fingerprint with the one from your provider.
3. **The key of this computer,** also only for a server: the app adds it to a Storage Box with the password, which is used once and not saved. For another server, copy the line and add it yourself.
4. **What to back up.** Your whole home folder is suggested.
5. **Mail when a backup fails,** if you want it. You need a mail account that can send with a password, and can send a test mail at once. Gmail and iCloud need an app password for it. Outlook.com does not work for sending.
6. **The recovery code:** keep it in a password manager or on paper, with the address of the backups. Without it, nobody can restore your files if the computer is lost.

If there are backups at that place already, the app asks for their recovery code. You can close the app on the way, and go on later. Mail can also be turned on, changed and turned off later, under "Backup settings…". So can "Back up on battery": without it, backups wait until the computer is plugged in.

#### The command line

Make the setup as the person whose files it is about, in an ordinary PowerShell window:

```powershell
cd ~\Downloads
curl.exe -fL -o rootcellar.exe https://github.com/tn8or/rootcellar/releases/latest/download/rootcellar-windows-amd64.exe
.\rootcellar.exe setup      # the first time, writes an example configuration and says where
notepad C:\ProgramData\Rootcellar\config.yaml
.\rootcellar.exe setup      # when you have filled it in; downloads restic and makes your recovery code
```

If you download [the program](https://github.com/tn8or/rootcellar/releases/latest/download/rootcellar-windows-amd64.exe) with a browser instead, rename it to `rootcellar.exe`.

Then search for PowerShell in the Start menu, choose "Run as administrator", and go to the same folder. If somebody else is the administrator, write the whole path of the folder, such as `C:\Users\Anna\Downloads`:

```powershell
cd ~\Downloads
.\rootcellar.exe install
```

This copies the program to `C:\Program Files\Rootcellar`, makes the command `rootcellar` known, and starts the service. You can then delete the downloaded one. Open a new PowerShell window, as those that were open do not know the command yet. The person who made the setup needs no administrator for these:

```powershell
rootcellar status   # when each folder was backed up, and what is wrong
rootcellar backup   # now, and not when it is time
rootcellar restore latest ~/Documents/letter.txt --to ~/restored
rootcellar stop     # until the computer restarts, or you start it
rootcellar start
rootcellar restart  # after you change the configuration
```

To update, download the new program and run `install` with it as administrator. To remove Rootcellar, run `.\rootcellar.exe uninstall` as administrator, with a downloaded program. It keeps the setup in `C:\ProgramData\Rootcellar`, and the backups.

**What you should know first:**

- **The service can read every file on the computer.** So the person who made the setup can have any file backed up and can restore it, also files of other people who use the computer. An administrator can do that too.
- **The backups must go to a place that nobody can misuse.** The service may change every file on the computer, and a link in the folder with the backups could make it delete others. So `install` refuses a folder on this computer that people other than administrators can change or move, and a share on this same computer. Use a server with SFTP, which is best anyway, as a disk in the same room can be lost with the computer. A disk with exFAT works too, as it has no links, but everybody who uses the computer can read and delete the files on it. A folder on this computer that only administrators can change works too. But restic must write there also when it only reads, so a person who is not an administrator cannot list or restore the backups in it. An administrator can, in a PowerShell window opened with "Run as administrator". Otherwise, leave out `install` and use `rootcellar run` in an ordinary window, which has only your own rights.
- **The service keeps to one setup.** `install` saves which data folder it is for and who made it. If that folder is replaced by a link, or somebody else gets access to change it, the service does not start the backups. No mail comes about that, as the settings for mail are in that folder. `rootcellar status` tells where the log is.
- **A share on the network** is opened by the service as the computer, and not as you. Many servers and home storage boxes refuse that, and `install` then tells. A server with SFTP does not have this problem. Write a share as `\\server\share`, as the service does not see your drive letters. It must be an ordinary Windows share (SMB).
- **Not tested yet:** a real share, a restart or shutdown during a backup, and Windows on ARM.

### Linux

Rootcellar works from the command line on Linux, and runs in the background with systemd. There is no window yet. On Debian, Ubuntu and the like, install the package. For a computer with an ARM processor, write `arm64` instead of `amd64`:

```sh
curl -fLO https://github.com/tn8or/rootcellar/releases/latest/download/rootcellar-linux-amd64.deb
sudo apt install ./rootcellar-linux-amd64.deb
rootcellar setup      # the first time, writes an example configuration and says where
rootcellar setup      # when you have filled it in; downloads restic and makes your recovery code
rootcellar install    # runs in the background from now on
```

On other systems, download [the program for amd64](https://github.com/tn8or/rootcellar/releases/latest/download/rootcellar-linux-amd64) or [for arm64](https://github.com/tn8or/rootcellar/releases/latest/download/rootcellar-linux-arm64), and make it executable with `chmod +x`. `install` then copies it to `~/.local/bin`, or to `/usr/local/bin` for root.

**Whose files:** who runs the commands decides that.

- **Your own files:** run everything as yourself, without `sudo`. Rootcellar then has only your rights. So that it also runs when you are not logged in, `install` lets your programs do that (`loginctl enable-linger`). It says so if the system refuses.
- **A whole server:** run everything as root, with `sudo` in front of both `setup` and `install`. Rootcellar can then read all files. `~` is the home folder of root, so write full paths, such as `/etc` and `/srv`. Root does not run a setup that belongs to somebody else.

The setup is in `~/.config/Rootcellar`, with the keys in files that only you can read. `rootcellar stop`, `start`, `restart`, `status` and `uninstall` work as on a Mac. The job is `rootcellar.service`, so `systemctl --user status rootcellar` works too, or without `--user` for root. What it does is in `service.log` in the folder with the setup.

To update, install the new package. The background job then starts again with the new program. Without the package, run `install` with the new program. Before you remove the package, run `rootcellar uninstall`, as the job otherwise stays and starts again if the package comes back. The setup and the backups are kept.

`keep_awake` does nothing on Linux, so a laptop may go to sleep during a backup. The backup goes on afterwards.

### Cloud storage (S3)

The backups can go to a bucket in a storage that works like Amazon S3. It is made for Cloudflare R2 first, and tested there.

1. Make a bucket at the storage provider. Give each computer a bucket or a folder of its own.
2. Make an access key that may read and write objects in that bucket only. At Cloudflare, that is [an R2 API token](https://developers.cloudflare.com/r2/api/tokens/) with "Object Read & Write" for the bucket. It has two parts, the access key ID and the secret access key.
3. Choose "Cloud storage (S3)" in the app. Or write the bucket in the configuration, and run `setup`, which asks for the key:

```yaml
target: s3:https://<account ID>.r2.cloudflarestorage.com/my-bucket/my-laptop
```

The key is stored with the other secrets, and never in the configuration. When you have made a new one, run `rootcellar setup --bucket-key`.

**Protect the backups against deletion,** as [malware](#malware-the-storage-must-keep-a-history) on the computer also has the access key. R2 has [bucket locks](https://developers.cloudflare.com/r2/buckets/bucket-locks/), which the access key cannot change. When the setup is finished, add a lock without an end for each of these, where `my-laptop` is the folder in the bucket:

- `my-laptop/config`
- `my-laptop/data/`
- `my-laptop/keys/`
- `my-laptop/snapshots/`

Do not lock `my-laptop/locks/` or `my-laptop/index/`, or the whole bucket. Rootcellar must be able to delete files there, and no backup can be made otherwise.

With the locks, nothing is ever deleted, so the bucket grows, and an old recovery code goes on working after `new-code`. `status` tells when old backups are kept because of it. To free the space, remove the locks at Cloudflare for a while. The next cleanup then works by itself. A lock that ends after some days is not enough: most of the data is from the first backup, and is unprotected when that is older.

### Faster backups on Windows

Windows Defender scans every file that restic opens, which slows down a backup of many small files. You can leave restic out of that. Rootcellar never does it by itself. In PowerShell as administrator:

```powershell
Add-MpPreference -ExclusionProcess "C:\Program Files\Rootcellar\restic\restic-0.19.1.exe"
```

Defender then does not scan files when this program opens them, but still does when others do. The rule is about this one version of restic, so a newer one needs a new rule. To undo it:

```powershell
Remove-MpPreference -ExclusionProcess "C:\Program Files\Rootcellar\restic\restic-0.19.1.exe"
```

The service has its own restic, which only administrators can change. If you made a rule before you installed the service, it is for `C:\ProgramData\Rootcellar\restic\restic-0.19.1.exe`, which the service does not use. Remove that one and add the new one.

### Prepare a computer for someone else

Make the setup on your own computer, in a folder of its own, and keep the recovery code:

```sh
./rootcellar setup --data-dir ~/for-anna     # as above, twice; write folders with ~, as in ~/Documents
./rootcellar export ~/anna.rootcellar --data-dir ~/for-anna   # shows the password of the file once
```

Send the file, and send the password another way. On the other computer:

```sh
./rootcellar import anna.rootcellar   # asks for the password
./rootcellar run
```

On Windows and a Mac, the window does this without the command line: open the app and choose "Use a setup file".

On Windows, write `.\rootcellar.exe` instead of `./rootcellar`. To run in the background, use `install` instead of `run`, as described for [the Mac app](#the-mac-app), [Windows](#windows) and [Linux](#linux).

macOS, Windows and Linux can use each other's files if the backups go to a server. The whole home folder is then backed up, as the folders differ. When the import has worked, delete the file and the folder that you prepared. One file is for one computer. If import says that the setup is not finished, for example without a connection, run it again later with the same file.

## License

[MPL 2.0](LICENSE)
