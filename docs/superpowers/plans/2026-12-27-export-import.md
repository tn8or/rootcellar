# Export and Import Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One person prepares a setup and hands it over as one encrypted file that another computer imports, on macOS or Windows.

**Architecture:** A new package `internal/transfer` owns the file: its content, its encryption with age, and the change of a configuration to another system. It knows nothing about the data folder. Two commands in `internal/cli` collect the content from a data folder and put it in place in another.

**Tech Stack:** Go 1.27, `filippo.io/age` v1.4.0, and the packages of stage 1.

**Spec:** `docs/design.md`, section "Preparing a computer for someone else"

## Global Constraints

- The repository is public: no personal details. Examples use `u12345` and `example.com`.
- Every Go file starts with `// SPDX-License-Identifier: MPL-2.0`.
- No secret in arguments, logs, state, configuration or error text. The file password is shown once by `export` and never stored.
- The recovery code is never in the file, and `import` never asks for it.
- No backup runs before the recovery code is confirmed. `export` refuses an unconfirmed setup, so an imported one counts as confirmed.
- Tests run on Linux, macOS and Windows, download nothing and never touch the login keychain.
- Texts are plain English for someone without a technical background.
- Exit codes: 0 success, 1 failure, 2 wrong usage.

## Review Focus

- The import is cut off or the computer is offline halfway: running it again finishes it.
- The password is typed with other letter case, spaces or without dashes: it works.
- The file is damaged, cut short, not ours, or from a newer version: a clear text, and nothing is changed.
- The other computer already has a setup, or an example configuration from `setup`: a setup is never replaced, an untouched example is.
- A folder from the file does not exist on the other computer: import says which.

## File Structure

| File | Job |
| --- | --- |
| `internal/secrets/file.go` | `InFolder(dir)`, the store in files, now on every system |
| `internal/sshconf/sshconf.go` | Read and set the private key |
| `internal/transfer/transfer.go` | `Bundle`, `Seal`, `Open`, the password |
| `internal/transfer/convert.go` | The configuration for another system |
| `internal/cli/transfer.go` | The commands `export` and `import` |

---

### Task 1: The file and its content

**Files:** Create `internal/transfer/transfer.go`, `internal/transfer/convert.go` and their tests. Modify `internal/secrets`, `internal/sshconf`, `internal/config`, `go.mod`.

**Interfaces — Produces:**

```go
package transfer

type Bundle struct {
	Version      int    // 1
	System       string // runtime.GOOS of the computer that exported
	Config       string // the text of config.yaml
	RepoKey      string
	RepositoryID string
	RecoveryKey  string // the ID of the key, not the code
	SSHKey       string // private key in PEM; empty for a local target
	HostKey      string // as in authorized_keys; empty for a local target
	SMTPPassword string
}

var ErrPassword, ErrNotOurs, ErrNewer error

func NewPassword() string                                 // 16 characters of a-z2-7 in groups of 4, 80 random bits
func Seal(b Bundle, password string) ([]byte, error)      // armored age, scrypt recipient
func Open(data []byte, password string) (Bundle, error)   // NormalizePassword is applied
func NormalizePassword(typed string) string
func ConfigFor(b Bundle, system string) (text string, err error)

package secrets
func InFolder(dir string) Store // files in dir on every system; Default on macOS stays the Keychain

package sshconf
func (f Files) PrivateKey() (pem string, err error)
func (f Files) SetPrivateKey(pem string) error // the same key again is no error; another key is, and nothing changes
```

- [ ] **Step 1: Write failing tests**
  - `TestSealOpen`: every field comes back; the output holds none of the secrets, also not as base64; two calls give different output.
  - `TestOpenRefuses`: wrong password gives `ErrPassword`; cut short or changed in any region gives an error; other text, another age file and an empty file give `ErrNotOurs`; `Version: 2` gives `ErrNewer`. No error text holds the password or content.
  - `TestPasswordForms`: upper case, spaces, no dashes and other kinds of dash open the file.
  - `TestConfigForSameSystem`: the text is unchanged, comments included.
  - `TestConfigForOtherSystem`, both directions: one folder `~`, `every` is the shortest of the originals, target, retention and mail settings are equal after `config.Parse`, no original exclude is left, and the defaults for that system are there. The result passes `config.Parse` with a home folder of that system where the test system allows it.
  - `TestConfigForLocalTarget`: crossing with a local target gives an error that says the backups must go to a server.
  - `TestInFolder`: on every system, the secrets are in the folder with mode 0600, and on macOS the Keychain is not used.
  - `TestSetPrivateKey`: the public key follows; the same key again passes; another key is refused.
- [ ] **Step 2:** Run `go test ./internal/transfer ./internal/secrets ./internal/sshconf` and see them fail.
- [ ] **Step 3:** Implement. The scrypt work factor is age's default, with a lower one that only tests can set. `Open` limits the work factor it accepts, so that a hostile file cannot hang the program, and the size of the file to 1 MB. The system names in texts are "macOS" and "Windows".
  Defaults when crossing, relative to `~/`:
  - macOS: `Library/Caches`, `Library/Logs`, `Library/Containers/*/Data/Library/Caches`, `Library/Group Containers/*/Library/Caches`, `.Trash`, `.cache`, and everywhere `.DS_Store`.
  - Windows: `AppData/Local/Temp`, `AppData/Local/Microsoft/Windows/INetCache`, `AppData/Local/Microsoft/Windows/Explorer`, `AppData/Local/Microsoft/Windows/UsrClass.dat*`, `NTUSER.DAT*`, `ntuser.dat*`, `ntuser.ini`, and everywhere `Thumbs.db`, `Code Cache`, `GPUCache`.
- [ ] **Step 4:** Run the tests and `go vet` for linux, windows and darwin. Expected: `ok`.
- [ ] **Step 5:** Commit: `ROOT-7 add the file that carries a setup`.

### Task 2: The commands

**Files:** Create `internal/cli/transfer.go`, `cmd/rootcellar/transfer_test.go`. Modify `internal/cli/cli.go`, `internal/cli/session.go`, `internal/cli/setup.go`, `cmd/rootcellar/main.go`, `README.md`.

**Interfaces — Consumes:** everything from Task 1.

| Command | Does |
| --- | --- |
| `export <file>` | Proves that the setup works, writes the file, shows its password |
| `import <file>` | Asks for the password, puts the setup in place, proves that it works |

- [ ] **Step 1: Write failing tests**
  - `TestExportImport`, local target, all systems: prepare in one data folder, export, import in another with a new home folder, back up there, restore, compare bytes. The two machine IDs differ. The preparer's recovery code joins from a third folder and sees the backup.
  - `TestExportImportSFTP` on Linux: the same with a server; import asks for no fingerprint and no SSH key.
  - `TestExportRefuses`: no confirmed code; a home folder path without `~`; `smtp_user` without a stored password; the file exists; the repository cannot be opened. No file is left behind.
  - `TestExportOfUsedSetup`: with a successful backup in the state it asks, and anything but `yes` writes nothing.
  - `TestImportRefuses`: a setup that is there; a wrong password 5 times; a damaged file. The data folder is as before.
  - `TestImportOverExample`: the untouched example from `setup` is replaced.
  - `TestImportAgain`: stopped after each written file, a second import finishes.
  - `TestImportOffline`: the setup is in place, exit code 1, and the text says that it was not proven and what to do.
  - `TestDataDirSecrets`: with `--data-dir`, secrets are in that folder on every system.
- [ ] **Step 2:** Run `go test ./cmd/rootcellar ./internal/cli` and see them fail.
- [ ] **Step 3:** Implement.
  - `export` holds the lock. It checks with `Recognize` that the state is about this repository. It writes the file with mode 0600, reads it back and opens it with the password before it says that it is done.
  - `import` holds the lock and writes in this order: SSH key, host key, secrets, state, and `config.yaml` last, as that file marks the import as finished. The state gets a new machine ID, `RepositoryID`, `RecoveryKey` and `RecoveryConfirmed`. Values that are already there and equal are kept; others mean that there is another setup.
  - `import` ends by telling: where the configuration is; what is backed up; folders that do not exist; that the person who made the file has the recovery code; to delete the file; and the texts of `noMail`. If the repository already has backups from another computer, it says to restore first, as `setup --join` does.
  - `export` ends by telling: the password, once; to send it another way than the file; and to delete the prepared data folder when the import has worked.
- [ ] **Step 4:** Run all packages with `-race`, `gofmt`, and `go vet` for three systems. Expected: `ok`.
- [ ] **Step 5:** Commit: `ROOT-7 add export and import`.
