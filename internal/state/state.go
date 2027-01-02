// SPDX-License-Identifier: MPL-2.0

// Package state keeps what must survive a restart: last runs, open problems and
// whether the recovery code is confirmed. It never holds secrets.
package state

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// State is what one machine remembers.
type State struct {
	MachineID         string // random and fixed, so that a new host name changes nothing
	RecoveryConfirmed bool   // no backup may run before this is true
	RepositoryID      string // of the one that the rest is about; empty if not known
	RecoveryKey       string // ID of the confirmed recovery key in the repository
	PendingKey        string // ID of a new recovery key whose code is not confirmed yet
	Folders           map[string]FolderState
	LastForget        time.Time
	LastPrune         time.Time
	LastCheck         time.Time
	LastTrial         time.Time
	CleanupPaused     bool // after damage, until the user resumes it

	// PruneWaitFrom is when the last prune ended or, before there is one, when the first
	// backup had succeeded. Unfinished backups hold the prune back for a while after it.
	PruneWaitFrom time.Time
	// CheckedAll is when a check of all data last found nothing; zero if none has since
	// damage was found.
	CheckedAll time.Time

	// NotIndexed means that a backup may have sent data that restic does not find, as it
	// was cut off before that was in an index.
	NotIndexed bool

	Forget, Prune, Check, Trial Operation

	Running   time.Duration // how long the engine has run in total, without sleep
	BackingUp string        `json:"-"` // the folder whose backup runs now

	// Unplugged means that the computer ran on its battery at the last look, and that nothing is
	// started by itself meanwhile. It is never set if backups are made on battery too.
	Unplugged bool

	Reported      []string // problems that were reported, but not yet as solved
	TargetDown    bool     // it could not be reached or used since the last success
	TargetFull    []string // the jobs that found it full and have not succeeded since
	TargetKeeps   []string // the jobs that a rule of the storage has kept from deleting since they last succeeded
	LocalDiskFull bool     // on this machine, since the last success
	NoFullAccess  bool     // macOS kept the copy that looked last out of some folders
	WithoutAccess bool     // a person has said that the backups are not to wait for that

	Problems map[string]Problem // that are open
	Solved   map[string]Problem // that were mailed about, but not yet as solved

	MailError MailError // of the last attempt; empty if a mail was sent since
}

// MailError is why a mail could not be sent.
type MailError struct {
	At   time.Time
	Text string
	// NoneWaiting means that no mail has waited to be sent since, as when the problem
	// was solved first.
	NoneWaiting bool
}

// FolderState is about one folder. FailingFiles has the time when each file
// first could not be read; it may be nil.
type FolderState struct {
	LastSuccess, LastAttempt time.Time
	// NoSuccessSince is when the last successful backup ended or, before there is
	// one, when the first could have begun. LastSuccess is when it began.
	NoSuccessSince time.Time
	FailingFiles   map[string]time.Time
	Unreadable     int    // how many files the newest backup could not read; FailingFiles may hold fewer
	NoSnapshot     string // why the newest backup was made without a shadow copy, if it should have had one
	Shadowed       bool   // whether the newest backup read from a shadow copy
	Asked          bool   // a person asked for a backup, and none has ended since, or there is more to back up at once
	ByPerson       bool   // a person asked for a backup, and none has succeeded since, so it does not wait for mains power
	NoPower        bool   // the newest backup was stopped before it had ended, as the computer ran on its battery
	Failures       Failures
}

// Operation is about the attempts at something other than a backup. When it is due
// depends on State.LastForget and so on, which for a check or trial is also when it
// found damage.
type Operation struct {
	LastAttempt, LastSuccess time.Time
	NoSuccessSince           time.Time // as for a folder
	Failures                 Failures
}

// Failures is about what has failed since the last success.
type Failures struct {
	Count    int       // without those in Offline
	Offline  int       // from having no connection or being cut off, since the last other one
	Problems []string  // that a success solves
	Newest   string    // what the last failure was reported as; empty if it was not
	Kind     string    // of the last failure
	Text     string    // its message
	At       time.Time // when it was; before LastAttempt if a later attempt did not end
}

// Problem is something to send mail about.
type Problem struct {
	Since    time.Time
	Kind     string    // the newest one
	Text     string    // the newest message from restic
	MailedAt time.Time // zero until a mail about it was sent
	Mailed   []string  // the kinds that a mail was sent about, or the files
	Solved   time.Time // only set in State.Solved

	// If it is about something that is overdue, these are its last success and
	// State.Running when the time to catch up began.
	LastSuccess time.Time
	Running     time.Duration
}

// ErrNewer means that a newer version of the program has saved the state.
var ErrNewer = errors.New("from a newer version of Rootcellar")

// version is that of the file. It must change when an older program would lose or
// misread something. A file without one is from version 1.
const version = 1

// file is the layout of the file.
type file struct {
	Version int
	*State
}

// New returns an empty state with a new machine ID.
func New() *State {
	id := make([]byte, 16)
	rand.Read(id) // never fails
	return &State{MachineID: hex.EncodeToString(id), Folders: map[string]FolderState{}, Problems: map[string]Problem{}}
}

// Load reads the state. If there is no file, it returns a new one, whose
// machine ID is not fixed until it is saved. A damaged file is an
// error, as an empty state would hide problems and forget the machine's ID. So is one
// from a newer version, which is ErrNewer.
func Load(path string) (*State, error) {
	s := &State{}
	b, err := atomicfile.Read(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return New(), nil
	case err != nil:
		return nil, err
	default:
		// The version comes first, as a newer one may have changed anything else.
		var about struct{ Version int }
		if err := json.Unmarshal(b, &about); err == nil && about.Version > version {
			return nil, fmt.Errorf("the state file %s is %w, which this one cannot read", path, ErrNewer)
		}
		if err := json.Unmarshal(b, &file{State: s}); err != nil {
			return nil, fmt.Errorf("the state file %s is damaged: %w", path, err)
		}
		if s.MachineID == "" {
			return nil, fmt.Errorf("the state file %s is damaged: it has no machine ID", path)
		}
	}
	if s.Folders == nil {
		s.Folders = map[string]FolderState{}
	}
	if s.Problems == nil {
		s.Problems = map[string]Problem{}
	}
	return s, nil
}

// Save replaces the file. A crash leaves either the old or the new state.
func (s *State) Save(path string) error {
	b, err := json.MarshalIndent(file{version, s}, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, nil)
}
