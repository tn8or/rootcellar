// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/bucket"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/state"
	"github.com/tn8or/rootcellar/internal/transfer"
)

// export writes the setup to a file for another computer.
func (c *call) export() error {
	path, err := c.localPath(c.args[0])
	if err != nil {
		return err
	}
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("%s is already there. Choose the name of a new file", path)
	}
	lock, err := c.lock("export")
	if err != nil {
		return err
	}
	defer lock.Unlock()
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	content, used, err := s.exported()
	if err != nil {
		return err
	}
	if used {
		c.say("There are already backups from this setup, so a computer may be using it. If two\ncomputers do, they share the keys to the same backups, and either of them can destroy\nthose of the other.\n")
		if ok, err := c.person.yes(c.ctx, "Is the file for the computer that made the backups, or one that takes over from it?"); err != nil {
			return err
		} else if !ok {
			return errors.New("no file was made. Make a setup of its own for the other computer")
		}
	}
	c.say("Making the file. This can take a moment.")
	return s.handOver(path, content)
}

func hasBackedUp(st *state.State) bool {
	for _, f := range st.Folders {
		if !f.LastSuccess.IsZero() {
			return true
		}
	}
	return false
}

// exported returns what the file must hold, after it has shown that the setup works and
// fits another computer. used means that there are backups, from any computer.
func (s *session) exported() (b transfer.Bundle, used bool, err error) {
	none := transfer.Bundle{}
	text, err := os.ReadFile(s.dir.Config())
	if err != nil {
		return none, false, err
	}
	// Not the one that was loaded, as the person may be writing it now.
	if _, err := config.Parse(text, s.home); err != nil {
		return none, false, fmt.Errorf("%s: %w", s.dir.Config(), err)
	}
	if err := s.checkTilde(text); err != nil {
		return none, false, err
	}

	b = transfer.Bundle{System: runtime.GOOS, Config: string(text), Offered: strings.Join(s.offered(text), "\n")}
	if s.cfg.Alert.SMTPUser != "" {
		b.SMTPPassword, err = s.secrets.Get(secrets.SMTPPassword)
		if errors.Is(err, secrets.ErrNotFound) {
			return none, false, errors.New("the password for the mail server is not stored, so the other computer could not send mail. First run: " + s.command("setup --mail-password"))
		} else if err != nil {
			return none, false, fmt.Errorf("the password for the mail server: %w", err)
		}
	}

	s.say("Checking that the backups can be opened. This can take a moment.")
	repo, err := s.open()
	if err != nil {
		return none, false, err
	}
	if err := s.steps().Recognize(s.ctx, repo); err != nil {
		return none, false, engine.BlameTarget(s.cfg.Target, err)
	}
	if !s.state.RecoveryConfirmed {
		return none, false, errors.New("these are other backups than the ones that this setup was made for. To get a recovery code for them, run: " + s.command("setup"))
	}
	all, err := s.listSnapshots(repo)
	if err != nil && len(all) == 0 {
		return none, false, err
	}
	used = len(all) > 0 || hasBackedUp(s.state)
	b.RepositoryID, b.RecoveryKey = s.state.RepositoryID, s.state.RecoveryKey
	if b.RepoKey, err = s.secrets.Get(secrets.RepoKey); err != nil {
		return none, false, err
	}
	if s.cfg.Target.IsBucket() {
		if b.BucketKey, err = s.secrets.Get(secrets.BucketKey); err != nil { // which open has found
			return none, false, err
		}
	}
	if t := s.cfg.Target; t.IsServer() {
		if b.SSHKey, err = s.ssh.PrivateKey(); err != nil {
			return none, false, err
		}
		key, err := s.ssh.PinnedKey(t.Host, t.Port) // which open has found
		if err != nil {
			return none, false, err
		}
		b.HostKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	}
	return b, used, nil
}

// checkTilde refuses paths that only fit the home folder of this user.
func (s *session) checkTilde(text []byte) error {
	found, err := config.PathsWithoutTilde(text, s.home)
	if err != nil || len(found) == 0 {
		return err
	}
	lines := strings.Split(string(text), "\n")
	note := "The home folder has another name on another computer, so write ~ for it:\n"
	for _, p := range found {
		note += fmt.Sprintf("\n  line %d: %s\n  write the path as: %s\n", p.Line, strings.TrimSpace(lines[p.Line-1]), p.Better)
	}
	return notedError{fmt.Errorf("%s has paths that do not fit another computer", s.dir.Config()), strings.TrimSpace(note)}
}

// handOver writes the file and tells its password. If anything fails, there is no file,
// as nobody has the password to it.
func (s *session) handOver(path string, content transfer.Bundle) (err error) {
	password := transfer.NewPassword()
	sealed, err := transfer.Seal(content, password)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	_, err = f.Write(sealed)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}

	written, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	opened, err := transfer.Open(written, password)
	if err != nil {
		return fmt.Errorf("the file that was made cannot be opened: %w", err)
	}
	content.Version = opened.Version // which Seal has set
	if opened != content {
		return fmt.Errorf("the file does not hold the setup as it is. Save %s as UTF-8, and use only such characters in the mail password", s.dir.Config())
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}

	where := "It works on macOS, Windows and Linux. On\nanother system than this one, the whole home folder is backed up instead of the folders\nand exclude rules that you have chosen."
	if s.cfg.Target.IsLocal() {
		where = "That must have the same system as this one, and reach the backups at\n" + s.cfg.Target.Path + "."
	}
	if _, err := fmt.Fprintf(s.Out, `
The setup is in the file

  %s

Its password is only shown now:

  %s

Send the password another way than the file, for example by phone, as both together
open the backups. On the other computer, "rootcellar import" and the name of the file
sets everything up. %s

Use the file on one computer only.

Keep the recovery code. It is not in the file, and the other person is told that you
have it.

When the import has worked, delete the file and the data folder

  %s

as both can still open the backups.
`, path, password, where, s.dir); err != nil {
		return err
	}
	if s.keysInKeychain() {
		s.say("The keys are also in Keychain Access on this Mac, under the name Rootcellar.")
	}
	return nil
}

// keysInKeychain tells whether the secrets are outside the data folder.
func (c *call) keysInKeychain() bool { return runtime.GOOS == "darwin" && c.dataDir == "" }

var errOtherSetup = errors.New("this computer already has a setup, which is not replaced")

const unchanged = "Nothing was changed on this computer."

// importSetup puts the setup from a file in place.
func (c *call) importSetup() error {
	path, err := c.localPath(c.args[0])
	if err != nil {
		return err
	}
	b, err := c.openFile(path)
	if err != nil {
		return err
	}
	i, err := c.startImport(b)
	if err != nil {
		return err
	}
	defer i.lock.Unlock()
	c.say("Putting the setup in place, and checking that the backups can be opened. This can take\na few minutes the first time.")
	others, err := i.finish()
	unproven := unprovenError{}
	if err != nil && !errors.As(err, &unproven) {
		return err
	}
	s := i.s
	s.sayImported(i.converted())
	if err != nil {
		note := "No backups are made yet."
		if hasBackedUp(s.state) {
			note = "Backups were made with it before."
		}
		if advice := alert.Advice(err); advice != "" {
			note += "\n\nWhat to do: " + advice
		}
		return notedError{fmt.Errorf("the setup is in place, but not finished, as it was not shown to work: %w", unproven.error),
			note + "\n\nWhen that is done, import the same file again. That finishes the setup.\nKeep the file until then."}
	}
	c.say("\nIt works: this computer can open the backups. Delete the file\n\n  %s\n\nas it is no longer needed.\n", path)
	if others != nil {
		c.say("There are already backups from another computer.\n")
		s.sayRestoreFirst(others.Paths[0])
	} else {
		c.say("Start the backups with\n\n  %s", c.startCommand())
	}
	return nil
}

// importing is an import on its way, for the command and the window.
type importing struct {
	b    transfer.Bundle
	s    *session
	text string        // of the configuration, for this computer
	lock *datadir.Lock // which the caller unlocks

	finished, edited bool // from compare
}

// converted tells whether the configuration was made for this system from that of another.
func (i *importing) converted() bool { return i.b.System != runtime.GOOS && !i.edited }

// startImport finds out if the setup in b can be put in place here. It changes nothing but
// the data folder itself, and the home folder in it. It takes the lock, if there is no error.
func (c *call) startImport(b transfer.Bundle) (*importing, error) {
	s, text, err := c.usable(b)
	if err != nil {
		return nil, err
	}
	if err := c.dir.Create(); err != nil {
		return nil, err
	}
	lock, err := c.lock("import")
	if err != nil {
		return nil, err
	}
	i := &importing{b: b, s: s, text: text, lock: lock}
	i.finished, i.edited, err = s.compare(b, text)
	if err == nil && !i.finished { // or it is from a version that did not save it, and install asks
		err = c.saveHome()
	}
	if err != nil {
		lock.Unlock()
		return nil, err
	}
	return i, nil
}

// unprovenError is why a setup that is in place was not shown to work.
type unprovenError struct{ error }

func (e unprovenError) Unwrap() error { return e.error }

// finish puts the setup in place and opens the backups with it. It returns the newest
// snapshot of another computer, or nil. If the error is an unprovenError, the setup is in
// place, and the same import can be done again. So it can also after the other errors.
func (i *importing) finish() (others *restic.Snapshot, err error) {
	mailBefore, err := i.s.putInPlace(i.b, i.text, i.finished)
	if err != nil {
		return nil, notedError{fmt.Errorf("the setup is not fully in place: %w", err), "When that is solved, import the same file again to go on."}
	}
	others, err = i.s.prove(i.b.RepositoryID)
	if errors.Is(err, errOldFile) {
		return nil, i.s.takeBack(i.b, mailBefore, i.edited, err)
	} else if err != nil {
		return nil, unprovenError{err}
	}
	return others, nil
}

// openFile asks for the password of the file and returns its content.
func (c *call) openFile(path string) (b transfer.Bundle, err error) {
	sealed, err := readSealed(path)
	if err != nil {
		return b, err
	}
	ask := func() (string, error) { return c.person.askSecret(c.ctx, "Type or paste the password of the file: ") }
	err = c.askAgain(ask, func(typed string) (wrong, err error) {
		if strings.TrimSpace(typed) == "" {
			return errors.New("no password was typed"), nil
		}
		c.say("Opening the file. This can take a moment.")
		b, err = transfer.Open(sealed, typed)
		if errors.Is(err, transfer.ErrPassword) {
			return err, nil
		}
		return nil, err
	})
	if err != nil {
		return b, notedError{err, unchanged + " If it does not help to try again, ask the person who made the file to send it\nonce more, or to make a new one."}
	}
	return b, nil
}

// readSealed returns the content of a file from export, which still needs its password.
func readSealed(path string) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no file %s. Check its name and folder", path)
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	sealed, err := io.ReadAll(io.LimitReader(f, transfer.MaxSize+1))
	if err == nil {
		err = checkSealed(sealed)
		if err != nil {
			err = fmt.Errorf("%s: %w", path, err)
		}
	}
	return sealed, err
}

// checkSealed tells if this is another kind of file. It needs no password for that.
func checkSealed(sealed []byte) error {
	if _, err := transfer.Open(sealed, ""); !errors.Is(err, transfer.ErrPassword) {
		return err
	}
	return nil
}

// usable is fit with an error for the person.
func (c *call) usable(b transfer.Bundle) (*session, string, error) {
	s, text, err := c.fit(b)
	if err != nil {
		return nil, "", notedError{unusableError{err}, unchanged + " Ask the person who made the file for help."}
	}
	return s, text, nil
}

// unusableError is why nothing can be done with the setup in a file.
type unusableError struct{ error }

func (e unusableError) Error() string {
	return "the setup in the file cannot be used: " + e.error.Error()
}
func (e unusableError) Unwrap() error { return e.error }

// fit returns a session with the setup in b, and the text of its configuration for this
// computer. It changes nothing.
func (c *call) fit(b transfer.Bundle) (s *session, text string, err error) {
	if text, err = transfer.ConfigFor(b, runtime.GOOS); err != nil {
		return nil, "", err
	}
	home, err := c.dir.Home()
	if err != nil {
		return nil, "", err
	}
	cfg, err := config.Parse([]byte(text), home)
	if err != nil {
		return nil, "", err
	}
	if err := cfg.CheckOverlap(); err != nil {
		return nil, "", err
	}
	server := cfg.Target.IsServer()
	_, badKey := bucket.ParseKeys(b.BucketKey)
	if cfg.Target.IsBucket() && badKey != nil || b.RepoKey == "" || b.RepositoryID == "" || b.RecoveryKey == "" || server && (b.SSHKey == "" || b.HostKey == "") {
		return nil, "", errors.New("it is not complete")
	}
	if server {
		if _, err := ssh.ParsePrivateKey([]byte(b.SSHKey)); err != nil {
			return nil, "", fmt.Errorf("the SSH key: %w", err)
		}
		if _, err := parseHostKey(b.HostKey); err != nil {
			return nil, "", err
		}
	}
	s, err = c.newSession(cfg, home)
	return s, text, err
}

func parseHostKey(line string) (ssh.PublicKey, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, fmt.Errorf("the host key of the server: %w", err)
	}
	return key, nil
}

// compare gives s the state for the setup in b. Another setup on this computer is an
// error. finished means that an earlier import of b has got to its end. edited means that
// the person has changed the configuration since, and s then uses that one.
func (s *session) compare(b transfer.Bundle, text string) (finished, edited bool, err error) {
	var others []string
	there, err := os.ReadFile(s.dir.Config())
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && bytes.Equal(there, example):
	case err != nil:
		return false, false, err
	case string(there) == text:
		finished = true
	default:
		edited = true // or it is from another setup
	}

	s.state, err = state.Load(s.dir.State())
	switch {
	case err != nil:
		others = append(others, err.Error())
	case !s.state.RecoveryConfirmed:
		s.state = state.New()
	case s.state.RepositoryID != b.RepositoryID || s.state.RecoveryKey != b.RecoveryKey:
		others = append(others, "a finished setup in "+s.dir.State())
	}

	otherKey := false
	key, err := s.secrets.Get(secrets.RepoKey)
	if err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return false, false, fmt.Errorf("the key to the backups: %w", err)
	} else if err == nil && key != b.RepoKey {
		otherKey = true
		others = append(others, "a key to other backups")
	}
	private, err := s.ssh.PrivateKey()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, false, err
	} else if err == nil && private != b.SSHKey {
		others = append(others, "another SSH key in "+s.dir.SSH())
	}
	if edited {
		if len(others) == 0 && s.state.RecoveryConfirmed && key == b.RepoKey && private == b.SSHKey {
			return true, true, s.useEdited()
		}
		others = append([]string{"the configuration " + s.dir.Config()}, others...)
	}
	if len(others) == 0 {
		return finished, false, nil
	}

	note := unchanged + " This was found:\n\n  " + strings.Join(others, "\n  ") + "\n\nAsk the person who made the file what to do."
	if otherKey && s.keysInKeychain() {
		note += " The key is in the Keychain of this Mac, so it does not\nhelp to move files."
	} else {
		note += " If you are sure that the old setup is no\nlonger needed, move the folder\n\n  " + string(s.dir) + "\n\nto another place, and import the file again."
	}
	return false, false, notedError{errOtherSetup, note}
}

// useEdited makes s use the configuration that is there instead of the one in the file.
func (s *session) useEdited() error {
	const again = " and import the same file again."
	there, err := s.loadConfig()
	if err != nil {
		return notedError{fmt.Errorf("the configuration cannot be used: %w", err), unchanged + " Correct " + s.dir.Config() + "\n" + again[1:]}
	}
	if !sameTarget(there.cfg.Target, s.cfg.Target) {
		return notedError{fmt.Errorf("the configuration %s has another target than the file", s.dir.Config()),
			fmt.Sprintf("%s The configuration has the target\n\n  %s\n\nand the file is for\n\n  %s\n\nWrite the target of the file in the configuration%s\nIf the other target is right, ask the person who made the file for help.",
				unchanged, address(there.cfg.Target), address(s.cfg.Target), again)}
	}
	s.cfg, s.version = there.cfg, there.version
	return nil
}

func sameTarget(a, b config.Target) bool {
	if a.IsLocal() && b.IsLocal() {
		return paths.Same(filepath.Clean(a.Path), filepath.Clean(b.Path))
	}
	return strings.EqualFold(a.Host, b.Host) && a.Port == b.Port && a.User == b.User && a.Path == b.Path && a.Bucket == b.Bucket && a.Plain == b.Plain
}

// putInPlace writes the setup in b. The configuration is last, as it shows that the rest
// is there. After an import that was finished, the person may have changed the mail
// password or the key of the bucket, or approved a new host key, so those are kept. mailBefore is a mail password
// that was there before the first import, or "".
func (s *session) putInPlace(b transfer.Bundle, text string, finished bool) (mailBefore string, err error) {
	if t := s.cfg.Target; t.IsServer() {
		if err := s.ssh.SetPrivateKey(b.SSHKey); err != nil {
			return "", err
		}
		var pinned ssh.PublicKey
		if finished {
			if pinned, err = s.ssh.PinnedKey(t.Host, t.Port); err != nil {
				return "", err
			}
		}
		if pinned == nil {
			key, err := parseHostKey(b.HostKey)
			if err != nil {
				return "", err
			}
			if err := s.ssh.Pin(t.Host, t.Port, key); err != nil {
				return "", err
			}
		}
	}
	for _, secret := range []struct{ name, value string }{{secrets.RepoKey, b.RepoKey}, {secrets.BucketKey, b.BucketKey}, {secrets.SMTPPassword, b.SMTPPassword}} {
		if secret.value == "" {
			continue
		}
		if finished {
			if _, err := s.secrets.Get(secret.name); err == nil {
				continue
			}
		}
		if secret.name == secrets.SMTPPassword && !finished {
			if mailBefore, err = s.secrets.Get(secret.name); err != nil && !errors.Is(err, secrets.ErrNotFound) {
				return "", err
			}
		}
		if err := s.secrets.Set(secret.name, secret.value); err != nil {
			return "", err
		}
	}
	if !s.state.RecoveryConfirmed {
		// export only takes a setup whose recovery code is confirmed.
		s.state.RepositoryID, s.state.RecoveryKey, s.state.RecoveryConfirmed = b.RepositoryID, b.RecoveryKey, true
		if err := s.state.Save(s.dir.State()); err != nil {
			return "", err
		}
	}
	if finished {
		return "", nil
	}
	if b.Offered != "" && b.System == runtime.GOOS {
		if err := s.keepOffered(strings.Split(b.Offered, "\n")); err != nil {
			return "", err
		}
	}
	return mailBefore, atomicfile.Write(s.dir.Config(), []byte(text), atomicfile.UserAndAdministrators)
}

// errOldFile means that the repository is not, or no longer, the one of the file.
var errOldFile = errors.New("the file is no longer valid")

// prove opens the repository with what is in place. It returns the newest snapshot of
// another computer, or nil.
func (s *session) prove(id string) (others *restic.Snapshot, err error) {
	repo, err := s.open()
	if err != nil {
		return nil, err
	}
	got, err := repo.ID(s.ctx)
	if err = engine.BlameTarget(s.cfg.Target, err); restic.KindOf(err) == restic.WrongPassword {
		return nil, fmt.Errorf("%w, as its key does not open the backups: %w", errOldFile, err)
	} else if err != nil {
		return nil, err
	}
	if got != id {
		return nil, fmt.Errorf("%w, as there are other backups now at %s", errOldFile, address(s.cfg.Target))
	}
	all, err := s.listSnapshots(repo)
	if err != nil {
		return nil, err
	}
	for _, snapshot := range all {
		if snapshot.Machine != s.state.MachineID && len(snapshot.Paths) > 0 && (others == nil || snapshot.Time.After(others.Time)) {
			others = &snapshot
		}
	}
	return others, nil
}

// takeBack removes what this and earlier imports have written from a file that is no
// longer valid, so that a new one can be imported. All of it is still in the file. A mail
// password that was replaced is put back. A configuration that the person has edited gets
// another name. A setup that has made backups is kept.
func (s *session) takeBack(b transfer.Bundle, mailBefore string, edited bool, why error) error {
	if hasBackedUp(s.state) {
		return notedError{why, "This computer has made backups with this setup, so it is kept as it was.\nAsk the person who made the file for the recovery code, and run this, which asks for\nit:\n\n  " + s.command("setup --join")}
	}
	const ask = "Ask the person who made the file for a new file."
	kept := ""
	var err error
	if edited {
		old := s.dir.Config() + ".old"
		kept = "\n\nYour changed configuration is now " + old
		err = os.Rename(s.dir.Config(), old)
	}
	if err == nil {
		err = s.removeImport(b, mailBefore)
	}
	if err != nil {
		return notedError{why, fmt.Sprintf("%s What was put in place could not be removed again, so\nmove the folder %s to another place before you import that: %v", ask, s.dir, err)}
	}
	return notedError{why, ask + " What this one had put in place was removed again, so you\ncan import the new file in the same way." + kept}
}

func (s *session) removeImport(b transfer.Bundle, mailBefore string) error {
	// The configuration, the state and the key are those of the file, or compare had refused.
	err := errors.Join(removeIfThere(s.dir.Config()), removeIfThere(s.dir.State()), removeIfThere(s.dir.Offered()), removeIfThere(s.dir.HomeFile()), s.secrets.Delete(secrets.RepoKey))
	if t := s.cfg.Target; t.IsServer() {
		key, keyErr := parseHostKey(b.HostKey)
		if keyErr == nil {
			keyErr = s.ssh.Remove(t, b.SSHKey, key)
		}
		err = errors.Join(err, keyErr)
	}
	if b.BucketKey != "" {
		err = errors.Join(err, s.secrets.Delete(secrets.BucketKey))
	}
	if b.SMTPPassword == "" {
		return err
	}
	switch now, mailErr := s.secrets.Get(secrets.SMTPPassword); {
	case errors.Is(mailErr, secrets.ErrNotFound) || mailErr == nil && now != b.SMTPPassword:
		return err // the person has changed it since
	case mailErr != nil:
		return errors.Join(err, mailErr)
	case mailBefore != "":
		return errors.Join(err, s.secrets.Set(secrets.SMTPPassword, mailBefore))
	}
	return errors.Join(err, s.secrets.Delete(secrets.SMTPPassword))
}

func removeIfThere(path string) error {
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// sayImported tells what is in place now, whether it was shown to work or not. converted
// means that the configuration was made for this system from that of another.
func (s *session) sayImported(converted bool) {
	s.say("\nThe setup is in place, to back up\n")
	var missing []string
	for _, f := range s.cfg.Folders {
		s.say("  %s", s.folderName(f.Path))
		s.sayOwnFiles(f.Path)
		if _, err := os.Stat(f.Path); errors.Is(err, fs.ErrNotExist) && !s.isPhotos(f.Path) { // which is made later
			missing = append(missing, f.Path)
		}
	}
	s.say("\nto\n\n  %s\n\nas this configuration says:\n\n  %s", address(s.cfg.Target), s.dir.Config())
	if converted {
		s.say("\nThe setup was made on another system than this one, so the folders and exclude rules\nthat were chosen there cannot be used. The whole home folder is backed up instead,\nwithout caches and other things that can be made again. The configuration lists them.")
	}
	if note := s.cloudNote(); note != "" {
		s.say("\n%s", note)
	}
	if missing != nil {
		s.say("\nWarning: these do not exist on this computer, so they cannot be backed up yet:\n\n  %s\n\nMake them, or change the configuration.", strings.Join(missing, "\n  "))
	}
	s.say("\nThe person who made the file has the recovery code. It is needed to get the files back\nif this computer is lost, so make sure that you can reach that person.")
	if warning := s.noMail(); warning != "" {
		s.say("\n%s", warning)
	}
}
