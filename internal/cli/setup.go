// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/setup"
	"github.com/tn8or/rootcellar/internal/sshconf"
)

const (
	codeTries      = 5
	connectTimeout = 30 * time.Second
)

//go:embed example.yaml
var exampleText string

// example is the configuration that setup writes when there is none.
var example = exampleFor(runtime.GOOS)

func exampleFor(system string) []byte {
	return newConfig(system, exampleTop, exampleTarget, exampleFolders)
}

// The parts of the example that a person fills in.
const (
	exampleTop = `# The configuration of Rootcellar. Fill in the target and the folders, and run
# "rootcellar setup" again.`
	exampleTarget = ` Remove the # in front of one of these lines and change it.
# On a server, the path after the host is relative to the login folder.
#target: sftp://u12345-sub1@u12345-sub1.your-storagebox.de:23/backup
#target: s3:https://s3.example.com/my-bucket/my-laptop
#target: /Volumes/Backup disk/rootcellar
#target: /mnt/backup/rootcellar
#target: \\server\share\rootcellar`
	exampleFolders = `  - path: ~/Documents
    every: 4h
  - path: ~/Pictures
    every: 24h
    exclude: ["*.lrdata"] # only in this folder`
)

// newConfig returns a configuration with the suggestions for system.
func newConfig(system, top, target, folders string) []byte {
	return []byte(strings.NewReplacer("{{top}}", top, "{{target}}", target, "{{folders}}", folders,
		"{{exclude}}", config.SuggestedExcludes(system),
		"{{cloud_files}}", config.CloudFilesSetting(false),
		"{{threads}}", config.ThreadsSetting(0),
		"{{connections}}", config.ConnectionsSetting(0),
		"{{history}}", config.HistorySetting(-1),
		"{{photos}}", config.PhotosSetting(system),
		"{{keep_awake}}", config.KeepAwakeSetting(true),
		"{{on_battery}}", config.OnBatterySetting(true)).Replace(exampleText))
}

func (c *call) setup() error {
	if c.join && c.newRepository {
		return usageError("--join is for backups that exist, so it cannot be used with --new-repository")
	}
	if err := c.dir.Create(); err != nil {
		return err
	}
	lock, err := c.lock("setup")
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if _, err := os.Stat(c.dir.Config()); errors.Is(err, fs.ErrNotExist) {
		if err := c.saveHome(); err != nil {
			return err
		}
		if err := atomicfile.Write(c.dir.Config(), example, atomicfile.UserAndAdministrators); err != nil {
			return err
		}
		if err := c.keepOffered(c.offered(example)); err != nil { // before the person removes some
			return err
		}
		c.say("There was no configuration, so an example was written to\n\n  %s\n\nOpen it in a text editor, fill in where the backups go and what to back up,\nand run this again:\n\n  %s", c.dir.Config(), c.command("setup"))
		return errDone
	}
	s, err := c.load()
	if err != nil {
		return err
	}
	c.say("The configuration is\n\n  %s\n", c.dir.Config())
	// If the setup was finished, or was before its state was damaged, it is from a version
	// that did not save the home folder. This may be another person, so install asks.
	if _, err := os.Stat(c.damagedState()); errors.Is(err, fs.ErrNotExist) && !s.state.RecoveryConfirmed {
		if err := c.saveHome(); err != nil {
			return err
		}
	}
	if err := s.connect(); err != nil {
		return err
	}
	if c.join {
		err = s.joinRepository()
	} else {
		err = s.makeRepository()
	}
	if err != nil {
		return err
	}
	if err := s.askMailPassword(); err != nil {
		return err
	}
	if c.join {
		c.say("\nSetup is done.\n")
		s.sayRestoreFirst(s.cfg.Folders[0].Path)
	} else {
		c.say("\nSetup is done. Start the backups with\n\n  %s", c.startCommand())
		if c.dataDir != "" {
			c.say("\nOr hand this setup to another computer, which then makes the backups, with\n\n  %s", c.command("export <file>"))
		}
	}
	if warning := s.noMail(); warning != "" {
		c.say("\n%s", warning)
	}
	return nil
}

// sayRestoreFirst is for a computer that may replace another one, which has backed up
// folder.
func (s *session) sayRestoreFirst(folder string) {
	s.say("If this computer replaces another one, restore your files first. Otherwise the next\nbackups are of folders where they are missing. For example:\n\n  %s\n  %s\n\nWhen your files are back in place, start the backups with\n\n  %s",
		s.command(`snapshots "`+folder+`"`),
		s.command(`restore latest "`+folder+`" --to "`+filepath.Join(s.home, "restored")+`"`),
		s.startCommand())
}

// connect makes sure that the target can be used, after the user has approved the
// server if it is new.
func (s *session) connect() error {
	t := s.cfg.Target
	if t.IsLocal() {
		if err := s.checkDisk(); err != nil {
			return err
		}
		return s.prepare()
	} else if t.IsBucket() {
		if err := s.askBucketKey(); err != nil {
			return err
		}
		return s.prepare()
	}
	pinned, err := s.ssh.PinnedKey(t.Host, t.Port)
	if err != nil {
		return err
	}
	if pinned == nil {
		if err := s.approveServer(); err != nil {
			return err
		}
	}
	return s.prepare()
}

// checkDisk makes sure that the folder for the backups is there or can be made. restic would
// make every folder that is missing, also on a computer whose disk for the backups is not
// connected.
func (s *session) checkDisk() error {
	path := s.cfg.Target.Path
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return nil // or restic tells why it cannot be used
	}
	if _, err := os.Stat(filepath.Dir(path)); err != nil {
		return fmt.Errorf("the folder for the backups cannot be made: %w. Connect the disk, or make the folder %s", err, filepath.Dir(path))
	}
	return nil
}

func (s *session) approveServer() error {
	t := s.cfg.Target
	public, err := s.ssh.EnsureKey()
	if err != nil {
		return err
	}
	s.say("This computer logs in with an SSH key. Add this line to the keys that the server\n%s allows for the user %s:\n\n  %s\n", t.Host, t.User, public)
	if sshconf.IsStorageBox(t.Host) {
		s.say("For a Storage Box, Hetzner tells how to do that here:\n\n  https://docs.hetzner.com/storage/storage-box/ssh-keys/add-ssh-keys/\n")
	}
	if _, err := s.person.ask(s.ctx, "Press Enter when it is there: "); err != nil {
		return err
	}
	key, fingerprint, err := s.hostKey()
	if err != nil {
		return err
	}
	s.say("\nThe server %s has a key with this fingerprint:\n\n  %s (%s)\n\nYour provider can tell you what it should be. If it is not the same, another\ncomputer may be pretending to be the server.\n", t.Host, fingerprint, key.Type())
	if ok, err := s.person.yes(s.ctx, "Is it the same?"); err != nil {
		return err
	} else if !ok {
		return errors.New("the server was not approved, so nothing was set up")
	}
	return s.ssh.Pin(t.Host, t.Port, key)
}

func (s *session) hostKey() (ssh.PublicKey, string, error) {
	ctx, cancel := context.WithTimeout(s.ctx, connectTimeout)
	defer cancel()
	return sshconf.FetchHostKey(ctx, s.cfg.Target.Host, s.cfg.Target.Port)
}

// loggedIn calls f, and again each time that the user has had a chance to add the
// key to the server.
func (s *session) loggedIn(f func() error) error {
	for {
		err := f()
		if restic.KindOf(err) != restic.AuthRejected {
			return err
		}
		public, keyErr := s.ssh.EnsureKey()
		if keyErr != nil {
			return errors.Join(err, keyErr)
		}
		s.say("\nThe server rejects the login. The keys that it allows for the user %s must have\nthis line:\n\n  %s\n", s.cfg.Target.User, public)
		if _, askErr := s.person.ask(s.ctx, "Press Enter to try again, or Ctrl-C to stop: "); askErr != nil {
			return errors.Join(err, askErr)
		}
	}
}

func (s *session) steps() *setup.Setup {
	return &setup.Setup{Repo: s.repo, Secrets: s.secrets, State: s.state, StatePath: s.dir.State(), NewRepository: s.newRepository}
}

// makeRepository does the first setup, or finds that it is done.
func (s *session) makeRepository() error {
	confirmed := s.state.RecoveryConfirmed
	if !confirmed && !s.newRepository {
		return s.makeCode()
	}
	key, err := s.secrets.Get(secrets.RepoKey)
	noKey := errors.Is(err, secrets.ErrNotFound)
	if noKey {
		key = setup.NewRecoveryCode() // which opens nothing, but shows if there is a repository
	} else if err != nil {
		return err
	}
	err = s.loggedIn(func() error { return s.repo(key).Open(s.ctx) })
	if err == nil && confirmed {
		if err := s.steps().Recognize(s.ctx, s.repo(key)); err != nil {
			return err
		}
		if !s.state.RecoveryConfirmed {
			s.say("These are other backups than the ones that this computer used before, so what it\nremembers about those no longer counts, and a new recovery code is needed.")
			return s.makeCode()
		}
	}
	switch {
	case err == nil && confirmed:
		s.say("Rootcellar is already set up. \"rootcellar new-code\" replaces the recovery code.")
		return nil
	case err == nil:
		s.say("An earlier setup was not finished. This goes on with what it made.")
		return s.makeCode()
	case restic.KindOf(err) == restic.WrongPassword && noKey:
		return notedError{fmt.Errorf("there are already backups at %s", address(s.cfg.Target)), `This computer has no key to them. Run "rootcellar setup --join" with their recovery code.`}
	case restic.KindOf(err) != restic.NoRepository:
		return err
	case !s.newRepository:
		return notedError{err, alert.Advice(err) + "\n\nIf you want to start over at " + address(s.cfg.Target) +
			" without the earlier backups, run \"rootcellar setup --new-repository\"."}
	}
	s.say("This starts over with a new, empty set of backups at\n\n  %s\n\nIt does not hold the earlier backups of this computer, and needs a new recovery\ncode.\n", address(s.cfg.Target))
	if ok, err := s.person.yes(s.ctx, "Is that what you want?"); err != nil {
		return err
	} else if !ok {
		return errors.New("nothing was changed")
	}
	return s.makeCode()
}

func (c *call) newCode() error {
	lock, err := c.lock("new-code")
	if err != nil {
		return err
	}
	defer lock.Unlock()
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	if err := s.prepare(); err != nil {
		return err
	}
	if err := s.makeCode(); err != nil {
		return err
	}
	c.say("The new recovery code works, and the old one no longer does.")
	return nil
}

// makeCode shows a new recovery code, and lets the user prove that it was kept.
func (s *session) makeCode() error {
	steps := s.steps()
	var code string
	err := s.loggedIn(func() (err error) {
		code, err = steps.Begin(s.ctx)
		return err
	})
	if err != nil {
		return err
	}
	s.say("\nThis is your recovery code. It is only shown now:\n\n  %s\n\nIt opens the backups at\n\n  %s\n\nKeep both in a password manager or on paper, but not only on this computer. If\nthe computer is lost, nobody can get the files back without the code.\n", code, address(s.cfg.Target))
	err = s.askCode("Type or paste the recovery code, to show that you have kept it: ", steps.Confirm)
	if restic.KindOf(err) == restic.KeptByTarget && s.state.PendingKey == "" {
		return notedError{err, "Keep the new code. The storage has a rule against deletion, so the old code works\nuntil the rule is taken away. Then run \"rootcellar new-code\" again to get rid of it."}
	}
	if err != nil && s.state.RecoveryConfirmed {
		if s.state.PendingKey == "" { // the new code was confirmed
			return notedError{err, "Keep the new code. Run \"rootcellar new-code\" later to get rid of the old one."}
		}
		return notedError{err, "The old recovery code still works, and the new one is not in use."}
	}
	return err
}

// askCode asks for the recovery code until use accepts it.
func (s *session) askCode(question string, use func(ctx context.Context, typed string) error) error {
	ask := func() (string, error) { return s.person.ask(s.ctx, question) }
	return s.askAgain(ask, func(typed string) (wrong, err error) {
		if strings.TrimSpace(typed) == "" {
			return errors.New("no code was typed"), nil
		}
		err = use(s.ctx, typed)
		if restic.KindOf(err) == restic.WrongPassword {
			return errors.New("that is not the right recovery code"), nil
		}
		return nil, err
	})
}

// askAgain asks until use does not say that the answer is wrong, but only so many times.
func (c *call) askAgain(ask func() (string, error), use func(typed string) (wrong, err error)) error {
	for left := codeTries - 1; ; left-- {
		typed, err := ask()
		if err != nil {
			return err
		}
		wrong, err := use(typed)
		if wrong == nil {
			return err
		}
		if left == 0 {
			return fmt.Errorf("%w. Run the command again to start over", wrong)
		}
		c.say("%s. You can try %s more.", capital(wrong.Error()), count(left, "time"))
	}
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func (s *session) joinRepository() error {
	s.say("This gives this computer access to the backups at\n\n  %s\n", address(s.cfg.Target))
	return s.askCode("Type or paste the recovery code: ", func(ctx context.Context, typed string) error {
		return s.loggedIn(func() error { return s.steps().Join(ctx, typed) })
	})
}

func (s *session) askMailPassword() error {
	cfg := s.cfg.Alert
	if cfg.SMTPUser == "" {
		return nil
	}
	if !s.mailPassword {
		if _, err := s.secrets.Get(secrets.SMTPPassword); !errors.Is(err, secrets.ErrNotFound) {
			return err
		}
	}
	password, err := s.person.askSecret(s.ctx, fmt.Sprintf("\nPassword for the user %s at the mail server %s: ", cfg.SMTPUser, cfg.SMTPHost))
	if err != nil && !errors.Is(err, errNoAnswer) {
		return err
	}
	if password == "" {
		if s.noMail() == "" { // or that tells what it means
			s.say("No password was given, so the old one is kept.")
		}
		return nil
	}
	if err := s.secrets.Set(secrets.SMTPPassword, password); err != nil {
		return err
	}
	s.say("The password is stored. This shows if it works:\n\n  %s", s.command("test-mail"))
	return nil
}

// trustServer works while another copy runs, as it only replaces files that ssh
// reads each time.
func (c *call) trustServer() error {
	s, err := c.load()
	if err != nil {
		return err
	}
	t := s.cfg.Target
	if !t.IsServer() {
		return errors.New("the backups do not go to a server, so there is no key to trust")
	}
	old, err := s.ssh.PinnedKey(t.Host, t.Port)
	if err != nil {
		return err
	}
	if old == nil {
		return fmt.Errorf(`the server %s has not been approved before. Run "rootcellar setup"`, t.Host)
	}
	key, fingerprint, err := s.hostKey()
	if err != nil {
		return err
	}
	if before := ssh.FingerprintSHA256(old); before == fingerprint {
		c.say("The key of the server %s has not changed:\n\n  %s", t.Host, fingerprint)
		return nil
	} else {
		c.say("The server %s has another key than the one that was approved.\n\n  Old: %s (%s)\n  New: %s (%s)\n", t.Host, before, old.Type(), fingerprint, key.Type())
	}
	c.say("Ask your provider if the server really has a new key, and what its fingerprint\nis. Otherwise another computer may be pretending to be the server.\n")
	if ok, err := c.person.yes(c.ctx, "Has the provider confirmed the new key?"); err != nil {
		return err
	} else if !ok {
		return errors.New("nothing was changed, so no backups are made to this server")
	}
	if err := s.ssh.Pin(t.Host, t.Port, key); err != nil {
		return err
	}
	if err := s.ssh.Check(t); err != nil {
		return err
	}
	c.say("The new key is trusted. The next backup uses it.")
	return nil
}

// address writes a target as in the configuration.
func address(t config.Target) string {
	if t.IsLocal() {
		return t.Path
	} else if t.IsBucket() {
		return t.BucketURL()
	}
	u := url.URL{Scheme: "sftp", User: url.User(t.User), Host: net.JoinHostPort(t.Host, strconv.Itoa(t.Port)), Path: "/" + t.Path}
	return u.String()
}
