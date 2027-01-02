// SPDX-License-Identifier: MPL-2.0

// Package datadir is about the folder where Rootcellar keeps its own files: who may
// use it, which copy of the program does, and what another copy asks that one to do.
package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/paths"
)

// Dir is the data folder.
type Dir string

// Default returns the usual data folder of this system.
func Default() (Dir, error) {
	if runtime.GOOS == "windows" {
		if base := os.Getenv("ProgramData"); base != "" {
			return Dir(filepath.Join(base, "Rootcellar")), nil
		}
		return "", errors.New("%ProgramData% is not set")
	}
	base, err := os.UserConfigDir() // ~/Library/Application Support on macOS
	return Dir(filepath.Join(base, "Rootcellar")), err
}

func (d Dir) path(name string) string { return filepath.Join(string(d), name) }

// The files and folders in it.
func (d Dir) Config() string { return d.path("config.yaml") }
func (d Dir) State() string  { return d.path("state.json") }

// History is how the backups went, as runlog.Add saves it.
func (d Dir) History() string { return d.path("history.json") }

// Offered has the suggested exclude rules that the person has decided about.
func (d Dir) Offered() string { return d.path("offered.json") }

// HomeFile is where SetHome saves the home folder.
func (d Dir) HomeFile() string { return d.path("home") }

// Log is for a copy that the system has started.
func (d Dir) Log() string { return d.path("service.log") }

// Progress is about the backup that runs. Only a running copy keeps it up to date.
func (d Dir) Progress() string { return d.path("progress.json") }

// Traffic is for the network traffic of the restic that is running now.
func (d Dir) Traffic() string { return d.path("traffic.json") }

// Photos is for what is fetched from the Photos library of a Mac.
func (d Dir) Photos() string  { return d.path("photos") }
func (d Dir) Cloud() string   { return d.path("cloud") }
func (d Dir) Secrets() string { return d.path("secrets") }
func (d Dir) SSH() string     { return d.path("ssh") }
func (d Dir) Restic() string  { return d.path("restic") }
func (d Dir) Cache() string   { return d.path("cache") }

// Create makes the folder if there is none, so that only the user can use it. On
// Windows, SYSTEM and Administrators can too. An empty one is limited in the same
// way. One with files in it is refused if others may have put them there or can change
// them.
func (d Dir) Create() error {
	if err := os.MkdirAll(filepath.Dir(string(d)), 0o755); err != nil {
		return err
	}
	if err := makePrivate(string(d)); !errors.Is(err, fs.ErrExist) {
		return err
	}
	entries, err := os.ReadDir(string(d))
	if err != nil {
		return err
	}
	return checkPrivate(string(d), len(entries) == 0)
}

// Home returns the home folder of the person who made the setup, which is what ~ means
// there. The program may run as somebody else, such as SYSTEM on Windows. Without a
// saved one, as in a setup from before it was saved, it is that of Person, or of the current
// user if that is not known.
func (d Dir) Home() (string, error) {
	b, err := atomicfile.Read(d.HomeFile())
	if errors.Is(err, fs.ErrNotExist) {
		if p, err := d.Person(); err == nil {
			return p.Home, nil
		}
		return os.UserHomeDir()
	} else if err != nil {
		return "", err
	}
	home := strings.TrimRight(string(b), "\r\n")
	if err := checkHome(home); err != nil {
		return "", fmt.Errorf("the file %s is damaged: %w. Write the full path of the home folder of the person whose files are backed up in it", d.HomeFile(), err)
	}
	return home, nil
}

// SetHome saves what Home returns from now on, also for other users.
func (d Dir) SetHome(home string) error {
	if err := checkHome(home); err != nil {
		return err
	}
	// It gets the access of the data folder, so that also the person who made that can
	// read it if an administrator saves it.
	return atomicfile.Write(d.HomeFile(), []byte(home+"\n"), nil)
}

func checkHome(home string) error {
	if !filepath.IsAbs(home) || strings.ContainsAny(home, "\r\n") {
		return fmt.Errorf("%q is not the full path of a home folder", home)
	}
	return nil
}

// HeldError means that another copy of the program has the lock.
type HeldError struct {
	Command string // the one that it runs; may be empty
	Hosted  bool   // whether the system has started it, and not a person
	Config  string // from Lock.UseConfig; empty if it has not read its configuration
	Version string // from Lock.ReportVersion; empty if it is too old to tell
	// Repository is from Lock.ReportRepository; empty if it has not looked.
	Repository string
	// NoFullAccess is from Lock.ReportRepository too: macOS keeps the copy out of some
	// folders that it is to back up.
	NoFullAccess bool
	// NoShare is from Lock.ReportNoShare: the copy cannot open a network share with a
	// folder that it is to back up.
	NoShare bool
	// NoMail is from Lock.ReportMail: the copy has no password for the mail server, so it
	// can tell nobody what goes wrong.
	NoMail bool
	// Since is when it took the lock; zero if it is too old to tell.
	Since time.Time
}

func (e *HeldError) Error() string {
	if e.Command == "" {
		return "another copy of Rootcellar is running"
	}
	return `another copy of Rootcellar is running ("rootcellar ` + e.Command + `")`
}

var errLocked = errors.New("locked")

const lockName = "lock"

// Hosted is added to the command for Lock by a copy that the system has started.
const Hosted = " (background)"

// Lock is held by the only copy of the program that may change the state, until
// Unlock or the end of the process.
type Lock struct {
	f          *os.File
	command    string
	config     string
	version    string
	repository string
	noAccess   bool
	noShare    bool
	noMail     bool
	since      time.Time
}

// Dir returns the folder that the lock is in. On Windows, it is without links, and nobody
// can move the folder or make it a link while the lock is held. So it is what a copy with
// more rights than the owner of the folder must use from then on.
func (l *Lock) Dir() (Dir, error) {
	path, err := realPath(l.f)
	return Dir(filepath.Dir(path)), err
}

// Lock takes the lock. command is what others are told. The error is a *HeldError if
// another copy has it.
func (d Dir) Lock(command string) (*Lock, error) {
	root, err := os.OpenRoot(string(d))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := openLock(root, "")
	if err != nil {
		return nil, err
	}
	return takeLock(f, command)
}

// takeLock locks f, which openLock has returned.
func takeLock(f *os.File, command string) (*Lock, error) {
	l := &Lock{f: f, command: command}
	var err error
	// Holder has the lock for a moment, which must not stop anybody.
	for range 10 {
		if err = lockFile(f); !errors.Is(err, errLocked) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err == nil {
		l.since = time.Now()
		if err = f.Truncate(0); err == nil {
			err = l.write()
		}
	} else if errors.Is(err, errLocked) {
		held := readHolder(f)
		err = &held
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return l, nil
}

// openLock opens the file for the lock in the folder root, or makes it. On Windows, SYSTEM
// does this in the folder of a person, who must not be able to send it to another file with
// a link. If only is not "", the file must be in the folder with that path.
func openLock(root *os.Root, only string) (*os.File, error) {
	place := filepath.Join(root.Name(), lockName)
	open := func() (*os.File, error) { return os.OpenFile(place, os.O_RDWR, 0) }
	f, err := open()
	if errors.Is(err, fs.ErrNotExist) {
		made, makeErr := root.OpenFile(lockName, os.O_RDWR|os.O_CREATE, 0o600)
		if makeErr != nil {
			return nil, makeErr
		}
		made.Close()
		f, err = open() // as nobody can remove a file that is opened like this on Windows
	}
	if err != nil {
		return nil, err
	}
	path, err := realPath(f)
	switch {
	case err != nil:
	case !strings.EqualFold(filepath.Base(path), lockName):
		err = fmt.Errorf("%s is a link to %s. Delete the link", place, path)
	case only != "" && !paths.Same(filepath.Dir(path), only):
		err = fmt.Errorf("the background job does not use the data folder, as %s now leads to %s: %w", only, filepath.Dir(path), errNotApproved)
	default:
		err = paths.OneName(f)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// UseConfig tells others which configuration this copy uses, by its fingerprint.
func (l *Lock) UseConfig(fingerprint string) error {
	l.config = fingerprint
	return l.write()
}

// RepositoryOpened says that the copy could open the backups.
const RepositoryOpened = "opened"

// The lines in the lock for the fields of HeldError with the same names.
const (
	noFullAccess = "no-full-access"
	noShare      = "no-share"
	noMail       = "no-mail"
	since        = "since "   // followed by the time
	version      = "version " // followed by it
)

// ReportVersion tells others which version of the program this is. It is told by the next
// UseConfig.
func (l *Lock) ReportVersion(v string) { l.version = v }

// ReportNoShare is for HeldError.NoShare. It is told by the next ReportRepository.
func (l *Lock) ReportNoShare() { l.noShare = true }

// ReportRepository tells others whether this copy could open the backups:
// RepositoryOpened, or in a word why not. It comes after UseConfig. refused, for
// HeldError.NoFullAccess, is told at the same time, so that nobody sees one without the other.
func (l *Lock) ReportRepository(result string, refused bool) error {
	l.repository, l.noAccess = result, refused
	return l.write()
}

// ReportMail tells others whether this copy lacks the password for the mail server.
func (l *Lock) ReportMail(missing bool) error {
	l.noMail = missing
	return l.write()
}

// write replaces what others are told, one line for each. An older program leaves out the
// notes that it does not know.
func (l *Lock) write() error {
	text := l.command + "\n" + l.config + "\n" + l.repository + "\n" + since + l.since.UTC().Format(time.RFC3339Nano)
	if l.version != "" {
		text += "\n" + version + l.version
	}
	if l.repository != "" && l.noAccess {
		text += "\n" + noFullAccess
	}
	if l.repository != "" && l.noShare {
		text += "\n" + noShare
	}
	if l.noMail {
		text += "\n" + noMail
	}
	if _, err := l.f.WriteAt([]byte(text), 0); err != nil {
		return err
	}
	return l.f.Truncate(int64(len(text)))
}

// Unlock lets another copy take the lock.
func (l *Lock) Unlock() { l.f.Close() }

// Holder tells which copy has the lock, if one has it. It changes nothing, and many may ask
// at the same time.
func (d Dir) Holder() (holder HeldError, held bool) {
	f, err := os.OpenFile(d.path(lockName), os.O_RDWR, 0)
	if err != nil {
		return HeldError{}, false
	}
	defer f.Close()
	if !errors.Is(probeLock(f), errLocked) {
		return HeldError{}, false
	}
	return readHolder(f), true
}

func readHolder(f *os.File) HeldError {
	b := make([]byte, 400)
	n, _ := f.ReadAt(b, 0) // io.EOF, as it is shorter
	command, rest, _ := strings.Cut(string(b[:n]), "\n")
	command, hosted := strings.CutSuffix(command, Hosted)
	config, rest, _ := strings.Cut(rest, "\n")
	repository, rest, _ := strings.Cut(rest, "\n")
	notes := strings.Split(rest, "\n")
	h := HeldError{Command: command, Hosted: hosted, Config: config, Repository: repository,
		NoFullAccess: slices.Contains(notes, noFullAccess), NoShare: slices.Contains(notes, noShare), NoMail: slices.Contains(notes, noMail)}
	for _, note := range notes {
		if text, ok := strings.CutPrefix(note, since); ok {
			h.Since, _ = time.Parse(time.RFC3339Nano, text) // zero if it is damaged
		} else if v, ok := strings.CutPrefix(note, version); ok {
			h.Version = v
		}
	}
	return h
}
