// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/setup"
	"github.com/tn8or/rootcellar/internal/sshconf"
	"github.com/tn8or/rootcellar/internal/state"
)

// This is the first setup in the window, without a file from somebody else. Each step can be
// done again, and the recovery code is last. So whoever stops halfway goes on from there.

// Place is where the backups go, as the person fills it in. Kind is one of placeKinds.
type Place struct {
	Kind string `json:"kind"`
	Host string `json:"host"` // of a server, or the address of a storage with buckets
	User string `json:"user"` // these two for a server
	Port int    `json:"port"` // 0 for the usual one
	Path string `json:"path"` // on the server, in the bucket, or in this computer's own way
	// These are for a bucket. Secret is never told to the page. If it is empty, the one from
	// before is kept.
	Bucket string `json:"bucket"`
	KeyID  string `json:"keyId"`
	Secret string `json:"secret"`
}

// placeKinds are the kinds of place. Each makes the target of the configuration from what was
// filled in. A new kind also needs its case in placeOf, and in nextStep if the person must do
// something before it can be used.
var placeKinds = map[string]func(c *call, p Place) (target string, err error){
	"server": (*call).serverTarget,
	"folder": (*call).folderTarget,
	"bucket": (*call).bucketTarget,
}

func placeOf(t config.Target) Place {
	if t.IsLocal() {
		return Place{Kind: "folder", Path: t.Path}
	} else if t.IsBucket() {
		return Place{Kind: "bucket", Host: t.StorageURL(""), Bucket: t.Bucket, Path: t.Path}
	}
	return Place{Kind: "server", Host: t.Host, User: t.User, Port: t.Port, Path: t.Path}
}

// NewSetup is how far the first setup has come.
type NewSetup struct {
	// Next is "place", "approve" if the person must approve the server, "check" if CheckPlace
	// comes next, or "done" if the recovery code was confirmed.
	Next  string `json:"next"`
	Place Place  `json:"place"` // without a Kind if there is none yet
	Where string `json:"where"` // the place in words
}

// Checked is what there is at the place for the backups.
type Checked struct {
	// HasBackups is set if there are backups that this computer has no key to. They are joined
	// with their recovery code, or another place is chosen.
	HasBackups bool `json:"hasBackups"`
}

// OfferedServer is a server that the person must approve.
type OfferedServer struct {
	Host        string `json:"host"`
	Fingerprint string `json:"fingerprint"`
	KeyType     string `json:"keyType"`
	StorageBox  bool   `json:"storageBox"` // of Hetzner, which has its fingerprints on a page
}

// OwnKey is the public key that the server must allow.
type OwnKey struct {
	Line       string `json:"line"`
	User       string `json:"user"`
	Host       string `json:"host"`
	CanInstall bool   `json:"canInstall"` // InstallKey can put it there
}

// NewCode is a recovery code, which is only told once.
type NewCode struct {
	Code    string `json:"code"`
	Address string `json:"address"` // of the backups, which it opens
}

const (
	usualPort       = 22
	storageBoxPort  = 23 // where a Storage Box takes keys in the usual form
	usualServerPath = "backup"
	ownSubfolder    = "Rootcellar"
	newTop          = `# The configuration of Rootcellar, made in its window. After a change here, restart
# Rootcellar.`
	newFolder = `  - path: "~"
    every: 4h`
)

// BegunSetup tells how far the setup has come. It changes nothing.
func (a *App) BegunSetup(ctx context.Context) (_ NewSetup, err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return NewSetup{}, Explain(err)
	}
	b, err := c.begun()
	if err != nil {
		return NewSetup{}, newError(ctx, err)
	}
	return b, nil
}

func (c *call) begun() (NewSetup, error) {
	if has, err := c.hasConfig(); err != nil || !has {
		return NewSetup{Next: "place"}, err
	}
	s, err := c.load()
	if err != nil {
		return NewSetup{}, err
	}
	next, err := s.nextStep()
	place := placeOf(s.cfg.Target)
	if keys, err := s.bucketKeys(); err == nil && s.cfg.Target.IsBucket() {
		place.KeyID = keys.ID
	}
	return NewSetup{Next: next, Place: place, Where: inWords(s.cfg.Target)}, err
}

// nextStep is as in NewSetup.
func (s *session) nextStep() (string, error) {
	t := s.cfg.Target
	if s.state.RecoveryConfirmed {
		return "done", nil
	}
	if t.IsServer() {
		if key, err := s.ssh.PinnedKey(t.Host, t.Port); err != nil {
			return "", err
		} else if key == nil {
			return "approve", nil
		}
	}
	return "check", nil
}

// hasConfig tells whether there is a configuration that somebody has filled in.
func (c *call) hasConfig() (bool, error) {
	text, err := atomicfile.Read(c.dir.Config())
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && !bytes.Equal(text, example), err
}

// SetPlace writes where the backups go to the configuration, and makes one if there is none.
// Nothing is made at the place yet.
func (a *App) SetPlace(ctx context.Context, p Place) (_ NewSetup, err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return NewSetup{}, Explain(err)
	}
	b, err := c.setPlace(p)
	if err != nil {
		return NewSetup{}, newError(ctx, err)
	}
	return b, nil
}

func (c *call) setPlace(p Place) (NewSetup, error) {
	targetOf, ok := placeKinds[p.Kind]
	if !ok {
		return NewSetup{}, &AppError{"bad-place", "No place was chosen.", "Choose where the backups go."}
	}
	target, err := targetOf(c, p)
	if err != nil {
		return NewSetup{}, err
	}
	if err := c.dir.Create(); err != nil {
		return NewSetup{}, err
	}
	lock, err := c.lock("setup")
	if err != nil {
		return NewSetup{}, err
	}
	defer lock.Unlock()
	if st, err := state.Load(c.dir.State()); err != nil {
		return NewSetup{}, err
	} else if st.RecoveryConfirmed {
		return NewSetup{}, isSetUp()
	}
	if err := c.saveHome(); err != nil {
		return NewSetup{}, err
	}
	has, err := c.hasConfig()
	if err != nil {
		return NewSetup{}, err
	}
	text := newConfig(systemName, newTop, "\ntarget: "+quotedYAML(target), newFolder)
	if has {
		there, err := atomicfile.Read(c.dir.Config())
		if err == nil {
			text, err = config.Edit(there, config.Change{Target: &target})
		}
		if err != nil {
			return NewSetup{}, &AppError{"settings", "The settings on this computer cannot be changed here: " + err.Error(), "Correct the file " + c.dir.Config() + ", or remove it to begin again."}
		}
	}
	home, err := c.dir.Home()
	if err != nil {
		return NewSetup{}, err
	}
	cfg, err := config.Parse(text, home)
	if err != nil {
		return NewSetup{}, badPlace(err)
	}
	if err := cfg.CheckOverlap(); err != nil {
		return NewSetup{}, &AppError{"bad-place", "The backups cannot be kept in a folder that is backed up itself, and your own folder is.", "Choose a folder on another disk or on the network."}
	}
	if err := c.keepBucketKey(cfg, home, p); err != nil {
		return NewSetup{}, err
	}
	if err := atomicfile.Write(c.dir.Config(), text, atomicfile.UserAndAdministrators); err != nil {
		return NewSetup{}, err
	}
	return c.begun()
}

func isSetUp() *AppError {
	return &AppError{"running", "Rootcellar is already set up on this computer.", "Go back to see how your backups are."}
}

func badPlace(err error) *AppError {
	return &AppError{"bad-place", "This place cannot be used: " + placeInFile.ReplaceAllString(err.Error(), "") + ".", "Check what you have typed."}
}

// quotedYAML is text, which has no control characters, for the configuration.
func quotedYAML(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

// isHost tells whether text can be the name or the address of a server, and nothing more.
func isHost(text string) bool {
	return text != "" && !strings.ContainsAny(text, "/@\\?#%[]") && (!strings.Contains(text, ":") || net.ParseIP(text) != nil) &&
		!strings.ContainsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

func (c *call) serverTarget(p Place) (string, error) {
	host, user, path := strings.TrimSpace(p.Host), strings.TrimSpace(p.User), strings.TrimSpace(p.Path)
	bad := func(text, do string) (string, error) { return "", &AppError{"bad-place", text, do} }
	switch {
	case host == "":
		return bad("The name of the server is missing.", "Your provider can tell you what it is.")
	case !isHost(host):
		return bad("This is not the name of a server.", "Type only the name, as in u12345.your-storagebox.de. The user name and the port have their own fields.")
	case user == "":
		return bad("The user name is missing.", "Type the name that you log in to the server with.")
	case p.Port < 0 || p.Port > 65535:
		return bad("This is not a port.", "Type a number from 1 to 65535, or leave the field empty.")
	}
	port := p.Port
	if port == 0 {
		port = usualPort
		if sshconf.IsStorageBox(host) {
			port = storageBoxPort
		}
	}
	return address(config.Target{Host: host, User: user, Port: port, Path: cmp.Or(path, usualServerPath)}), nil
}

// folderTarget uses the folder itself if it has backups, and otherwise one in it, so that they
// are not mixed with other files.
func (c *call) folderTarget(p Place) (string, error) {
	path := p.Path
	if !filepath.IsAbs(path) || !utf8.ValidString(path) || strings.ContainsFunc(path, unicode.IsControl) {
		return "", &AppError{"bad-place", "This folder cannot be used.", "Choose another one."}
	}
	path = filepath.Clean(path)
	if _, err := os.Stat(path); err != nil {
		return "", &AppError{"bad-place", "The folder cannot be opened: " + err.Error(), "If it is on a disk, connect the disk. Then choose the folder again."}
	}
	target := path
	if !isRepository(path) {
		target = filepath.Join(path, ownSubfolder)
	}
	person := ""
	if who, err := c.dir.Person(); err == nil { // or the drives of whoever asks count
		person = who.ID
	}
	if drive := (*driveError)(nil); errors.As((&session{call: c}).checkPlaces([]string{path}, person), &drive) {
		do := "If it is on the network, choose it under Network, and not with its letter."
		if drive.better != "" {
			do = "Choose it under Network instead: " + drive.better
		}
		return "", &AppError{"bad-place", sentence(drive.what()) + ".", do}
	}
	err := c.checkSafety(target)
	if errors.Is(err, fs.ErrNotExist) { // a new folder gets its rights from the one it is in
		err = c.checkSafety(path)
	}
	if errors.Is(err, datadir.ErrUnsafeTarget) {
		return "", &AppError{"bad-place", "Rootcellar cannot keep the backups safely in " + path + ", as other programs on this computer could change what is there.",
			"Use a server, a folder on another computer on the network, or a disk that is formatted as exFAT."}
	} else if err != nil {
		return "", err
	}
	return target, nil
}

// isRepository tells whether restic has made its files in folder.
func isRepository(folder string) bool {
	for _, name := range []string{"config", "data", "keys"} {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			return false
		}
	}
	return true
}

// newSetup calls do with the setup that has begun, while no other command changes it.
func (a *App) newSetup(ctx context.Context, do func(*session) error) error {
	c, err := a.call(ctx)
	if err != nil {
		return Explain(err)
	}
	lock, err := c.lock("setup")
	if err != nil {
		return newError(ctx, err)
	}
	defer lock.Unlock()
	if has, err := c.hasConfig(); err != nil {
		return newError(ctx, err)
	} else if !has {
		return newError(ctx, errNotSetUp)
	}
	s, err := c.load()
	if err == nil {
		err = do(s)
	}
	if err != nil {
		return newError(ctx, err)
	}
	return nil
}

// unfinished is newSetup for what must not be done to a setup that is finished.
func (a *App) unfinished(ctx context.Context, do func(*session) error) error {
	return a.newSetup(ctx, func(s *session) error {
		if s.state.RecoveryConfirmed {
			return isSetUp()
		}
		return do(s)
	})
}

var errNoServer = &AppError{"other", "The backups do not go to a server.", "Go back, and choose where they go."}

// AskServer asks the server who it is. The person must compare that with what the provider says.
func (a *App) AskServer(ctx context.Context) (offered OfferedServer, err error) {
	defer a.shown(&err)
	a.offered = nil
	err = a.unfinished(ctx, func(s *session) error {
		t := s.cfg.Target
		if !t.IsServer() {
			return errNoServer
		}
		key, fingerprint, err := s.hostKey()
		if err != nil && ctx.Err() == nil {
			return &AppError{"not-reachable", "The server " + t.Host + " does not answer.", "Check its name and the port, and that this computer is online. A Storage Box must allow SSH, and access from outside Hetzner. You turn both on in Hetzner Console."}
		} else if err != nil {
			return err
		}
		a.offered = &offeredKey{t, key}
		offered = OfferedServer{Host: t.Host, Fingerprint: fingerprint, KeyType: key.Type(), StorageBox: sshconf.IsStorageBox(t.Host)}
		return nil
	})
	return offered, err
}

// offeredKey is what a server has shown, until the person has approved it.
type offeredKey struct {
	target config.Target
	key    ssh.PublicKey
}

// ApproveServer makes the key from AskServer the only one that is accepted from the server.
// fingerprint is the one that the person has seen.
func (a *App) ApproveServer(ctx context.Context, fingerprint string) (err error) {
	defer a.shown(&err)
	return a.unfinished(ctx, func(s *session) error {
		o := a.offered
		if o == nil || o.target != s.cfg.Target || ssh.FingerprintSHA256(o.key) != fingerprint {
			return &AppError{"other", "This server has not been asked who it is.", "Go back, and try again."}
		}
		if err := s.ssh.Pin(o.target.Host, o.target.Port, o.key); err != nil {
			return err
		}
		a.offered = nil
		return nil
	})
}

// OwnKey returns the key that this computer logs in with, and makes it if there is none.
func (a *App) OwnKey(ctx context.Context) (key OwnKey, err error) {
	defer a.shown(&err)
	err = a.unfinished(ctx, func(s *session) error {
		t := s.cfg.Target
		if !t.IsServer() {
			return errNoServer
		}
		line, err := s.ssh.EnsureKey()
		key = OwnKey{Line: line, User: t.User, Host: t.Host, CanInstall: sshconf.CanInstall(t)}
		return err
	})
	return key, err
}

// InstallKey puts our key on a Storage Box, with the password of its account. The password is
// used once, and not kept.
func (a *App) InstallKey(ctx context.Context, password string) (err error) {
	defer a.shown(&err)
	if password == "" {
		return &AppError{"wrong-password", "No password was typed.", "Type or paste the password of the account on the Storage Box."}
	}
	return a.unfinished(ctx, func(s *session) error {
		t := s.cfg.Target
		if !sshconf.CanInstall(t) {
			return &AppError{"other", "Rootcellar cannot add the key to this server.", "Copy the key, and add it yourself."}
		}
		limited, cancel := context.WithTimeout(ctx, connectTimeout)
		defer cancel()
		err := s.ssh.InstallKey(limited, t, password)
		switch {
		case err == nil || ctx.Err() != nil:
			return err
		case errors.Is(err, sshconf.ErrPassword):
			return &AppError{"wrong-password", "The server does not accept the user name and the password.", "It is the password of this account on the Storage Box, and not the one for your account at Hetzner. You can set a new one in Hetzner Console."}
		}
		return &AppError{"other", "The key was not added: " + err.Error(), "Try again, or copy the key and add it yourself."}
	})
}

// CheckPlace opens the place for the backups, and tells what is there. It makes nothing.
func (a *App) CheckPlace(ctx context.Context) (checked Checked, err error) {
	defer a.shown(&err)
	err = a.unfinished(ctx, func(s *session) error {
		if err := s.reach(); err != nil {
			return err
		}
		key, err := s.secrets.Get(secrets.RepoKey)
		if errors.Is(err, secrets.ErrNotFound) {
			key = setup.NewRecoveryCode() // which opens nothing, but shows if there is a repository
		} else if err != nil {
			return err
		}
		err = s.repo(key).Open(s.ctx)
		switch restic.KindOf(err) {
		case restic.WrongPassword:
			checked.HasBackups = true
			return nil
		case restic.NoRepository:
			return nil
		}
		return err
	})
	return checked, err
}

// reach is connect where nobody can be asked.
func (s *session) reach() error {
	t := s.cfg.Target
	if t.IsBucket() {
		return s.prepare()
	} else if t.IsLocal() {
		if err := s.checkDisk(); err != nil {
			return &AppError{"not-reachable", "The folder for the backups cannot be opened.", "Connect its disk, or choose another place."}
		}
	} else if key, err := s.ssh.PinnedKey(t.Host, t.Port); err != nil {
		return err
	} else if key == nil {
		return &AppError{"not-approved", "The server has not been approved yet.", "Go back, and approve it first."}
	} else if _, err := s.ssh.EnsureKey(); err != nil {
		return err
	}
	return s.prepare()
}

// NewCode makes the place for the backups ready, and a recovery code. An earlier code that was
// not confirmed no longer works.
func (a *App) NewCode(ctx context.Context) (code NewCode, err error) {
	defer a.shown(&err)
	err = a.unfinished(ctx, func(s *session) error {
		if err := s.reach(); err != nil {
			return err
		}
		made, err := s.steps().Begin(s.ctx)
		if restic.KindOf(err) == restic.WrongPassword {
			return &AppError{"has-backups", "There are backups here already, which this computer has no key to.", "Type their recovery code, or choose another place."}
		}
		code = NewCode{made, address(s.cfg.Target)}
		return err
	})
	if err != nil {
		return NewCode{}, err
	}
	return code, nil
}

// ConfirmCode finishes the setup, if typed is the code from NewCode. If it was confirmed
// before, it only shows that the backups can be opened.
func (a *App) ConfirmCode(ctx context.Context, typed string) (Imported, error) {
	return a.withCode(ctx, typed, "That is not the recovery code that was shown.", func(s *session) error {
		err := s.steps().Confirm(s.ctx, typed)
		if err != nil && s.state.RecoveryConfirmed {
			return nil // only an old code is still there, which the next new one removes
		}
		return err
	})
}

// JoinBackups finishes the setup with the recovery code of backups that are there already.
func (a *App) JoinBackups(ctx context.Context, typed string) (Imported, error) {
	return a.withCode(ctx, typed, "That is not the recovery code of these backups.", func(s *session) error {
		return s.steps().Join(s.ctx, typed)
	})
}

func (a *App) withCode(ctx context.Context, typed, wrong string, use func(*session) error) (done Imported, err error) {
	defer a.shown(&err)
	err = a.newSetup(ctx, func(s *session) error {
		if err := s.reach(); err != nil {
			return err
		}
		if !s.state.RecoveryConfirmed {
			if strings.TrimSpace(typed) == "" {
				return &AppError{"wrong-code", "No recovery code was typed.", "Type or paste the recovery code."}
			}
			if err := use(s); restic.KindOf(err) == restic.WrongPassword {
				return &AppError{"wrong-code", wrong, "Check it and try again. It is seven groups of four characters."}
			} else if err != nil {
				return err
			}
		}
		others, err := s.prove(s.state.RepositoryID)
		if err != nil {
			return err
		}
		done = s.imported(others)
		return nil
	})
	return done, err
}

// newError is err from a step of the setup, for the person.
func newError(ctx context.Context, err error) *AppError {
	known, held := (*AppError)(nil), (*datadir.HeldError)(nil)
	switch {
	case errors.As(err, &known):
		return known
	case ctx.Err() != nil:
		return &AppError{"cancelled", "This was stopped before it was done.", "Nothing is broken by that. Go on when you like."}
	case errors.As(err, &held) && held.Command == "run":
		return isSetUp()
	case errors.As(err, &held):
		return busyWith(held.Command)
	case errors.Is(err, errNotSetUp):
		return &AppError{"no-place", "No place for the backups was chosen yet.", "Choose where they go."}
	}
	switch restic.KindOf(err) {
	case restic.AuthRejected:
		return &AppError{"key-rejected", "The server does not let this computer log in yet.", "Add the key of this computer to the server. Then try again."}
	case restic.KeyRejected:
		return &AppError{"access-key", "The storage does not accept the access key, or does not let it write in this bucket.", "Check the name of the bucket, and at the storage provider that the key may read and write objects in it. Then go back, and type both parts of it again."}
	case restic.NoBucket:
		return &AppError{"no-bucket", "The storage has no bucket with this name.", "Make it at the storage provider, or go back and correct the name."}
	case restic.Offline:
		return &AppError{"not-reachable", "This computer cannot reach the place for the backups.", strings.TrimSpace(alert.Advice(err)) + " " + thenTry}
	}
	e := *Explain(err)
	e.Do = cmp.Or(unwrapped(e.Do), thenTry)
	return &e
}
