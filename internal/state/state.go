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
	"os"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// State is what one machine remembers.
type State struct {
	MachineID         string // random and fixed, so that a new host name changes nothing
	RecoveryConfirmed bool   // no backup may run before this is true
	RecoveryKey       string // ID of the confirmed recovery key in the repository
	PendingKey        string // ID of a new recovery key whose code is not confirmed yet
	Folders           map[string]FolderState
	LastForget        time.Time
	LastPrune         time.Time
	LastCheck         time.Time
	LastTrial         time.Time
	CleanupPaused     bool // after damage, until the user resumes it

	Forget, Prune, Check, Trial Operation

	Running   time.Duration // how long the engine has run in total, without sleep
	BackingUp string        `json:"-"` // the folder whose backup runs now

	Reported      []string // problems that were reported, but not yet as solved
	TargetDown    bool     // it could not be reached or used since the last success
	TargetFull    []string // the jobs that found it full and have not succeeded since
	LocalDiskFull bool     // on this machine, since the last success

	Problems map[string]Problem // that are open
	Solved   map[string]Problem // that were mailed about, but not yet as solved
}

// FolderState is about one folder. FailingFiles has the time when each file
// first could not be read; it may be nil.
type FolderState struct {
	LastSuccess, LastAttempt time.Time
	// NoSuccessSince is when the last successful backup ended or, before there is
	// one, when the first could have begun. LastSuccess is when it began.
	NoSuccessSince time.Time
	FailingFiles   map[string]time.Time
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
	Count    int       // without those from having no connection
	Offline  int       // from having no connection, since the last other one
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

// Load reads the state. If there is no file, it returns an empty state with a
// new machine ID, which is not fixed until it is saved. A damaged file is an
// error, as an empty state would hide problems and forget the machine's ID.
func Load(path string) (*State, error) {
	s := &State{}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		id := make([]byte, 16)
		rand.Read(id) // never fails
		s.MachineID = hex.EncodeToString(id)
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(b, s); err != nil {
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
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, nil)
}
