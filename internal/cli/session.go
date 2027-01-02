// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/tn8or/rootcellar/internal/access"
	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/bucket"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/runlog"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/sshconf"
	"github.com/tn8or/rootcellar/internal/state"
)

var errNotSetUp = errors.New(`Rootcellar is not set up yet. Run "rootcellar setup" first`)

var errNoKey = errors.New(`this computer has no key to the backups. Run "rootcellar setup --join" with your recovery code, or "rootcellar setup" if there are no backups yet`)

// session is a call with what is in the data folder.
type session struct {
	*call
	cfg     *config.Config
	home    string // what ~ means in the configuration
	state   *state.State
	secrets secrets.Store
	ssh     sshconf.Files
	version string               // the fingerprint of cfg as it is in the file
	bin     string               // restic, after prepare
	sftp    []string             // restic's options to connect, after prepare
	bucket  *restic.BucketAccess // after prepare, if the backups go to a bucket

	photosTurn time.Duration // photos.Library.Turn
}

// lock makes this copy of the program the only one that changes anything.
func (c *call) lock(command string) (*datadir.Lock, error) {
	var lock *datadir.Lock
	var err error
	if c.folder != nil {
		lock, err = c.approval.Lock(c.folder, command)
	} else {
		lock, err = c.dir.Lock(command)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNotSetUp
	}
	var held *datadir.HeldError
	if errors.As(err, &held) {
		if held.Command == "run" {
			if held.Hosted {
				return nil, fmt.Errorf(`%w. It must be stopped before this can be done. Run "rootcellar stop" first, and "rootcellar start" when it is done`, err)
			}
			return nil, fmt.Errorf("%w. It must be stopped before this can be done", err)
		}
		return nil, fmt.Errorf("%w. Wait until it is done, or stop it", err)
	}
	return lock, err
}

// loadConfig reads the configuration. The state is empty.
func (c *call) loadConfig() (*session, error) {
	home, err := c.dir.Home()
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(c.dir.Config(), home)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNotSetUp
	} else if err != nil {
		return nil, err
	}
	return c.newSession(cfg, home)
}

// tools is the folder for restic, its cache and the log of the connections.
func (c *call) tools() datadir.Dir {
	if c.ToolsDir != "" {
		return datadir.Dir(c.ToolsDir)
	}
	return c.dir
}

// saveHome saves the home folder of the person who made the data folder, as the background
// job and an administrator have another one. One that is saved is never changed.
func (c *call) saveHome() error {
	if _, err := os.Stat(c.dir.HomeFile()); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	home, err := c.dir.Home()
	if err != nil {
		return err
	}
	return c.dir.SetHome(home)
}

// newSession returns a session with cfg, where ~ was home, and an empty state.
func (c *call) newSession(cfg *config.Config, home string) (*session, error) {
	version := cfg.Fingerprint()
	if err := leaveOut(cfg, string(c.dir)); err != nil {
		return nil, err
	}
	if err := c.addPhotos(cfg); err != nil {
		return nil, err
	}
	logs := ""
	if c.ToolsDir != "" {
		logs = c.tools().SSH()
	}
	return &session{call: c, cfg: cfg, home: home, version: version, state: &state.State{},
		secrets: c.Secrets(c.dir.Secrets(), c.dataDir != ""), ssh: sshconf.Files{Dir: c.dir.SSH(), LogDir: logs, Traffic: c.dir.Traffic()}}, nil
}

// load reads the configuration and the state. A command that changes the state must
// have the lock before.
func (c *call) load() (*session, error) {
	s, err := c.loadConfig()
	if err != nil {
		return nil, err
	}
	s.state, err = state.Load(c.dir.State())
	if errors.Is(err, state.ErrNewer) {
		return nil, notedError{err, `Install the newest version of Rootcellar. Your backups are not affected, and "rootcellar snapshots" and "rootcellar restore" still work.`}
	}
	if unreadable := (*fs.PathError)(nil); err != nil && !errors.As(err, &unreadable) {
		if !c.join {
			note := `Your backups are not affected. Run "rootcellar setup --join" with your recovery code to go on.`
			if _, err := s.secrets.Get(secrets.RepoKey); err == nil {
				note += "\n\nIf you have lost the recovery code, move the file " + c.dir.State() + ` to another folder and run "rootcellar setup". This computer still has its key to the backups, so that gives you a new code.`
			}
			return nil, notedError{err, note}
		}
		// Joining makes what is needed of a new one.
		aside := c.damagedState()
		if err := os.Rename(c.dir.State(), aside); err != nil {
			return nil, err
		}
		c.say("The state file is damaged. It is now %s, and a new one is made.\n", aside)
		s.state, err = state.Load(c.dir.State())
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// damagedState is where a state file that cannot be read is moved.
func (c *call) damagedState() string { return c.dir.State() + ".damaged" }

// loadSetUp is load for what needs a finished setup.
func (c *call) loadSetUp() (*session, error) {
	s, err := c.load()
	if err == nil && !s.state.RecoveryConfirmed {
		return nil, errNotSetUp
	}
	return s, err
}

// leaveOut keeps our own files, which include restic's cache, out of the backups:
// they change all the time, and hold the keys.
func leaveOut(cfg *config.Config, own string) error {
	own = paths.Resolve(own)
	for i := range cfg.Folders {
		f := &cfg.Folders[i]
		folder := paths.Resolve(f.Path)
		if _, inside := paths.Rel(own, folder); inside {
			return fmt.Errorf("folders[%d].path: %s holds Rootcellar's own files, which are not backed up", i, f.Path)
		}
		rel, inside := paths.Rel(folder, own)
		if !inside {
			continue
		}
		stored, err := restic.Resolve(f.Path)
		if err != nil {
			stored = f.Path
		}
		f.Exclude = append(f.Exclude, restic.EscapePattern(filepath.Join(stored, rel)))
	}
	return nil
}

// prepare gets restic and what it needs to connect ready.
func (s *session) prepare() (err error) {
	if s.cfg.Target.IsServer() {
		t := s.cfg.Target
		if s.ToolsDir != "" { // where all can read the other files, but not the log
			if err := datadir.Dir(s.tools().SSH()).Create(); err != nil {
				return err
			}
		}
		if key, err := s.ssh.PinnedKey(t.Host, t.Port); err != nil {
			return err
		} else if key == nil {
			return fmt.Errorf(`the server %s is new and not approved yet. Run "rootcellar setup"`, t.Host)
		}
		if err := s.ssh.Check(t); err != nil {
			return err
		}
		program, err := s.ownProgram()
		if err != nil {
			return err
		}
		if s.sftp, err = s.ssh.ResticArgs(program, t, s.cfg.Connections); err != nil {
			return err
		}
	}
	if s.cfg.Target.IsBucket() {
		keys, err := s.bucketKeys()
		if err != nil {
			return err
		}
		t := s.cfg.Target
		s.bucket = &restic.BucketAccess{KeyID: keys.ID, Secret: keys.Secret, Ask: func(ctx context.Context) error { return bucket.Check(ctx, t, keys) }}
	}
	s.bin, err = s.Restic(s.ctx, s.tools().Restic())
	return err
}

// repo returns the repository, opened with a password.
func (s *session) repo(password string) *restic.Repo {
	r := &restic.Runner{Bin: s.bin, Repo: sshconf.RepoURL(s.cfg.Target), Password: password, CacheDir: s.tools().Cache(), Threads: s.cfg.Threads, Connections: s.cfg.Connections}
	if s.cfg.Target.IsServer() {
		r.SFTPArgs, r.SSHLog = s.sftp, s.ssh.LogPath()
	} else if s.cfg.Target.IsBucket() {
		r.Bucket = s.bucket
	} else if s.ToolsDir != "" {
		r.Check = s.targetIsSafe
	}
	return &restic.Repo{R: r, Machine: s.state.MachineID, CloudFiles: s.cfg.CloudFiles, Snapshot: restic.CanSnapshot()}
}

// open returns the repository, opened with the key of this computer.
func (s *session) open() (*restic.Repo, error) {
	key, err := s.secrets.Get(secrets.RepoKey)
	if errors.Is(err, secrets.ErrNotFound) {
		return nil, errNoKey
	} else if err != nil {
		return nil, fmt.Errorf("the key to the backups: %w", err)
	}
	if s.cfg.Target.IsLocal() && s.ToolsDir != "" {
		// What is checked is also what restic gets, and not what is in the configuration.
		if s.cfg.Target.Path, err = datadir.TargetPath(s.cfg.Target.Path); err != nil {
			return nil, err
		}
		if err := s.targetIsSafe(s.ctx); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	if err := s.prepare(); err != nil {
		return nil, err
	}
	repo := s.repo(key)
	repo.OnProgress = (&progress.Writer{Path: s.dir.Progress(), Now: time.Now}).Update
	return repo, nil
}

// openToRead returns the repository for commands that only read it. They work while
// another copy runs, so their ssh has files of its own, which done removes. They also
// work without the state, as that must not keep anybody from the backups, but then
// repo.Machine is "".
func (c *call) openToRead() (repo *restic.Repo, done func(), err error) {
	_, repo, done, err = c.reader()
	return repo, done, err
}

// readers counts the readers of this program, as the app can have more than one at a time.
var readers atomic.Int64

// reader is openToRead, and also returns the session.
func (c *call) reader() (s *session, repo *restic.Repo, done func(), err error) {
	s, err = c.loadConfig()
	if err != nil {
		return nil, nil, func() {}, err
	}
	if st, err := state.Load(c.dir.State()); err == nil && st.RecoveryConfirmed { // or it is a new one
		s.state = st
	}
	s.ssh.Tag, s.ssh.Traffic = fmt.Sprintf("%d-%d", os.Getpid(), readers.Add(1)), ""
	repo, err = s.open()
	return s, repo, s.ssh.RemoveTagged, err
}

// reading calls read, which only reads from repo. If a cleanup has locked it, which
// can last for hours, read is called again without a lock.
func (c *call) reading(repo *restic.Repo, read func() error) error {
	err := read()
	if restic.KindOf(err) != restic.Locked || repo.R.NoLock {
		return err
	}
	fmt.Fprintln(c.Err, "The backups are being cleaned up. This goes on meanwhile, but if it fails, try again later.")
	repo.R.NoLock = true
	return read()
}

// noMail is what the user should know if no mail can be sent as things are set up, or "".
func (s *session) noMail() string {
	if s.cfg.Alert.MailTo != "" { // there is a server too, or the configuration is refused
		switch err := s.checkMailPassword(); {
		case err != nil && !errors.Is(err, secrets.ErrNotFound):
			return fmt.Sprintf("The password for the mail server cannot be read, so nobody will be told when a backup fails: %v", err)
		case err != nil:
			return `The password for the mail server is not stored, so no mail can be sent and nobody will be told when a backup fails. To store it, run: ` + s.command("setup --mail-password")
		}
		return ""
	}
	return s.noMailSetUp()
}

// checkMailPassword tells why there is no password for the mail server, if one is needed:
// secrets.ErrNotFound if none is stored.
func (s *session) checkMailPassword() error {
	if s.cfg.Alert.MailTo == "" || s.cfg.Alert.SMTPUser == "" {
		return nil
	}
	password, err := s.secrets.Get(secrets.SMTPPassword)
	if err == nil && password == "" {
		err = secrets.ErrNotFound
	}
	return err
}

// noMailSetUp is the part of noMail that reads no password.
func (s *session) noMailSetUp() string {
	if s.cfg.Alert.MailTo != "" {
		return ""
	}
	return fmt.Sprintf("No mail is set up, so nobody will be told when a backup fails. For that, add alert.mail_to and alert.smtp_host to %s.", s.dir.Config())
}

func (s *session) mailer() alert.Mailer {
	return s.Mail(s.cfg.Alert, func() (string, error) {
		password, err := s.secrets.Get(secrets.SMTPPassword)
		if errors.Is(err, secrets.ErrNotFound) {
			err = errors.New(`it is not stored; run "rootcellar setup --mail-password"`)
		}
		return password, err
	})
}

func hostName() string {
	name, err := os.Hostname()
	if err != nil {
		return "unknown computer"
	}
	return name
}

func (s *session) alerter() *alert.Alerter {
	return &alert.Alerter{Photos: s.photosFolder(), MacJob: onMac && s.Hosted, ReadsOpenFiles: restic.CanSnapshot(), CloudFiles: s.cfg.CloudFiles && restic.KnowsCloudFiles, OnlyOnMains: !s.cfg.OnBattery, State: s.state, Cfg: s.cfg.Alert, Folders: s.cfg.Folders, Mail: s.mailer(), Now: time.Now, Host: hostName()}
}

// engine returns an engine that also sends the mails.
func (s *session) engine(repo *restic.Repo) *engine.Engine {
	alerter := s.alerter()
	var keepAwake func(bool)
	if s.cfg.KeepAwake && s.KeepAwake != nil {
		keepAwake = s.KeepAwake(func(err error) {
			s.logger().Printf("the computer may go to sleep during a backup, as it cannot be kept awake: %v", err)
		})
	}
	e := &engine.Engine{
		KeepAwake: keepAwake,
		Cfg:       s.cfg, State: s.state, StatePath: s.dir.State(), Repo: s.withPhotos(repo),
		Now: time.Now, Report: alerter.Report, Remember: s.remember,
		AfterTick: func(ctx context.Context) {
			if ctx.Err() != nil {
				return // nothing can be sent now
			}
			s.sendMail(ctx, alerter)
		},
	}
	if !s.cfg.OnBattery {
		e.OnBattery = s.OnBattery
	}
	if s.Hosted { // a copy that a person has started has the access of the terminal
		e.Access = func() (string, bool) { return access.Refused(s.cfg, s.home) }
	}
	return e
}

// remember adds a backup to the history. That it fails is no reason to stop the backups.
func (s *session) remember(f config.Folder, began, ended time.Time, result restic.BackupResult, err error) {
	if err := runlog.Add(s.dir.History(), runlog.NewRun(f.Path, began, ended, result, err), s.cfg.History); err != nil {
		s.logger().Printf("the history was not saved: %v", err)
	}
}

// sendMail sends what is due, and saves the state, which remembers that.
func (s *session) sendMail(ctx context.Context, alerter *alert.Alerter) {
	if err := alerter.Flush(ctx); err != nil {
		s.logger().Print(err)
	}
	s.saveState()
}

func (s *session) saveState() {
	if err := s.state.Save(s.dir.State()); err != nil {
		s.logger().Printf("the state was not saved: %v", err)
	}
}

func (s *session) logger() *log.Logger { return log.New(s.Err, "", log.LstdFlags) }
