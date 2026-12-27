// SPDX-License-Identifier: MPL-2.0

// Package setup makes the repository and its two keys: the daily key, which
// stays on the machine, and the recovery code, which only the user keeps.
package setup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/state"
)

// The labels of our keys in the repository. The daily key that made the
// repository has the user's name instead, as restic chooses that.
const (
	recoveryUser = "recovery"
	dailyUser    = "daily"
)

const (
	base32     = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	codeLength = 28 // characters without dashes, of 5 bits each
	groupSize  = 4
)

// Setup prepares a machine for backups. An interrupted step is finished by
// running it again.
type Setup struct {
	Repo      func(password string) *restic.Repo
	Secrets   secrets.Store
	State     *state.State
	StatePath string

	// NewRepository lets Begin make a new repository on a machine that has used
	// one, if there is none at the target. It has no effect on one that is there.
	NewRepository bool
}

// NewRecoveryCode returns 140 random bits as 7 groups of 4 characters. The code
// is a restic password as it is, dashes included.
func NewRecoveryCode() string {
	b := make([]byte, codeLength)
	rand.Read(b) // never fails
	for i := range b {
		// 256 is a multiple of 32, so every character is equally likely.
		b[i] = base32[int(b[i])%len(base32)]
	}
	return group(string(b))
}

func group(code string) string {
	var groups []string
	for g := range slices.Chunk([]byte(code), groupSize) {
		groups = append(groups, string(g))
	}
	return strings.Join(groups, "-")
}

var bareCode = regexp.MustCompile(fmt.Sprintf("^[%s]{%d}$", base32, codeLength))

// NormalizeCode returns a typed or pasted code as NewRecoveryCode wrote it.
// Letter case, white space and dashes of any kind do not matter. What cannot be
// a code is returned without surrounding white space, and opens nothing.
func NormalizeCode(input string) string {
	bare := strings.Map(func(r rune) rune {
		// Cf has the soft hyphen and characters without width. The minus sign
		// is not among the dashes.
		if unicode.IsSpace(r) || unicode.In(r, unicode.Pd, unicode.Cf) || r == '\u2212' {
			return -1
		}
		return unicode.ToUpper(r)
	}, input)
	if !bareCode.MatchString(bare) {
		return strings.TrimSpace(input)
	}
	return group(bare)
}

// Begin makes the repository if there is none, and a new recovery code. An
// earlier code that is confirmed keeps working until Confirm has got the new one,
// so that the user is never without a code, and backups may go on meanwhile. If
// the repository belongs to another machine or installation, the error says to
// use Join, and nothing is changed.
func (s *Setup) Begin(ctx context.Context) (code string, err error) {
	daily, err := s.Secrets.Get(secrets.RepoKey)
	stored := err == nil
	if errors.Is(err, secrets.ErrNotFound) {
		daily = newDailyKey()
	} else if err != nil {
		return "", err
	}
	repo := s.Repo(daily)

	// A new key also tells whether there is a repository: it gives
	// WrongPassword or NoRepository.
	keys, err := repo.Keys(ctx)
	switch restic.KindOf(err) {
	case restic.WrongPassword:
		return "", fmt.Errorf("the repository exists, but this machine has no key to it; use Join with its recovery code: %w", err)
	case restic.NoRepository:
		if s.usedRepository() && !s.NewRepository {
			return "", fmt.Errorf("this machine has used a repository that is not there now; connect the disk or check the target: %w", err)
		}
		if err := s.create(ctx, repo, daily, stored); err != nil {
			return "", err
		}
	default:
		if err != nil {
			return "", err
		}
	}

	for _, k := range keys {
		if s.isLeftover(k, keys) {
			if err := repo.RemoveKey(ctx, k.ID); err != nil {
				return "", err
			}
		}
	}
	code = NewRecoveryCode()
	if err := repo.AddKey(ctx, recoveryUser, code); err != nil {
		return "", err
	}
	_, key, err := s.openWithCode(ctx, code)
	if err != nil {
		return "", err
	}
	if err := s.update(func(st *state.State) { st.PendingKey = key.ID }); err != nil {
		return "", err
	}
	return code, nil
}

// usedRepository tells whether a repository must exist.
func (s *Setup) usedRepository() bool {
	if s.State.RecoveryKey != "" {
		return true
	}
	for _, f := range s.State.Folders {
		if !f.LastSuccess.IsZero() {
			return true
		}
	}
	return false
}

// create makes the repository. What the state says about an earlier one, such as
// its keys and the last backups, no longer holds.
func (s *Setup) create(ctx context.Context, repo *restic.Repo, daily string, stored bool) error {
	err := s.update(func(st *state.State) {
		*st = state.State{
			MachineID: st.MachineID,
			Folders:   map[string]state.FolderState{},
			Problems:  map[string]state.Problem{},
		}
	})
	if err != nil {
		return err
	}
	// Stored first, so that an interruption cannot lock us out.
	if !stored {
		if err := s.Secrets.Set(secrets.RepoKey, daily); err != nil {
			return err
		}
	}
	return repo.Init(ctx)
}

// isLeftover tells whether k is from a Begin that was not confirmed, or an old
// code that Confirm could not revoke. If the state is wrong about the confirmed
// key, or was lost, any other key may be the user's only code.
func (s *Setup) isLeftover(k restic.Key, keys []restic.Key) bool {
	if k.User != recoveryUser || k.Current || k.ID == s.State.RecoveryKey {
		return false
	}
	if s.State.RecoveryKey == "" {
		return k.ID == s.State.PendingKey
	}
	return slices.ContainsFunc(keys, func(k restic.Key) bool { return k.ID == s.State.RecoveryKey })
}

// Confirm checks that the code that the user typed is the one from the last
// Begin and opens the repository. After that, backups may run, and earlier codes
// are revoked. If only the revocation fails, the error says so, and the next
// Begin or Confirm finishes it.
func (s *Setup) Confirm(ctx context.Context, typed string) error {
	repo, key, err := s.openWithCode(ctx, typed)
	if err != nil {
		return err
	}
	pending := s.State.PendingKey
	// Without a pending key, the confirmed code may finish the revocation.
	if key.ID != pending && (pending != "" || key.ID != s.State.RecoveryKey) {
		return refused("this is an old recovery code, not the newest one")
	}
	keys, err := repo.Keys(ctx)
	if err != nil {
		return err
	}
	// Saved first, so that a code is only revoked once another is known to work.
	if err := s.setConfirmed(key.ID); err != nil {
		return err
	}
	for _, k := range keys {
		if k.User == recoveryUser && k.ID != key.ID {
			if err := repo.RemoveKey(ctx, k.ID); err != nil {
				return fmt.Errorf("the new recovery code works, but the old one is not revoked yet: %w", err)
			}
		}
	}
	return nil
}

// Join gives this machine a daily key to a repository that exists, for example
// after the old machine was lost. After that, backups may run.
func (s *Setup) Join(ctx context.Context, code string) error {
	repo, key, err := s.openWithCode(ctx, code)
	if err != nil {
		return err
	}
	daily, err := s.Secrets.Get(secrets.RepoKey)
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		daily = newDailyKey()
		// Stored first, so that the repository never has a key that we lost.
		if err := s.Secrets.Set(secrets.RepoKey, daily); err != nil {
			return err
		}
		err = repo.AddKey(ctx, dailyUser, daily)
	case err == nil:
		// A stored key that does not open the repository is one that an
		// interrupted Join did not add. It is used, not replaced, as it may
		// open another repository.
		err = s.Repo(daily).Open(ctx)
		if restic.KindOf(err) == restic.WrongPassword {
			err = repo.AddKey(ctx, dailyUser, daily)
		}
	}
	if err != nil {
		return err
	}
	return s.setConfirmed(key.ID)
}

// openWithCode returns the repository opened with a recovery code, and the
// code's key. Another key that opens it, such as the daily one, is refused: it
// would prove nothing about the code.
func (s *Setup) openWithCode(ctx context.Context, typed string) (*restic.Repo, restic.Key, error) {
	repo := s.Repo(NormalizeCode(typed))
	keys, err := repo.Keys(ctx)
	i := slices.IndexFunc(keys, func(k restic.Key) bool { return k.Current })
	switch {
	case i >= 0 && keys[i].User == recoveryUser:
		// The code works, even if another key could not be read.
		return repo, keys[i], nil
	case err != nil:
		return nil, restic.Key{}, err
	}
	return nil, restic.Key{}, refused("this is a key to the repository, but not a recovery code")
}

func refused(message string) error {
	return &restic.Error{Kind: restic.WrongPassword, ExitCode: -1, Message: message}
}

// setConfirmed saves that the user has the code of the key id.
func (s *Setup) setConfirmed(id string) error {
	return s.update(func(st *state.State) {
		st.RecoveryKey, st.PendingKey, st.RecoveryConfirmed = id, "", true
	})
}

// update changes the state and saves it. If that fails, nothing has changed.
func (s *Setup) update(change func(*state.State)) error {
	old := *s.State
	change(s.State)
	err := s.State.Save(s.StatePath)
	if err != nil {
		*s.State = old
	}
	return err
}

// newDailyKey returns 256 random bits as hex.
func newDailyKey() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}
