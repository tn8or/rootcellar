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
	LastTrial         time.Time
	CleanupPaused     bool
	Problems          map[string]Problem
}

// FolderState is about one folder. FailingFiles has the time when each file
// first could not be read; it may be nil.
type FolderState struct {
	LastSuccess, LastAttempt time.Time
	FailingFiles             map[string]time.Time
}

// Problem is an open problem. MailedAt is zero until a mail about it was sent.
type Problem struct {
	Since, MailedAt time.Time
	Text            string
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
