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

// Begin makes the repository if there is none, and a new recovery code, which
// replaces an earlier one. No backup may run until Confirm has got the code. If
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
	keys, err := listKeys(ctx, repo)
	missing := restic.KindOf(err) == restic.NoRepository
	switch {
	case restic.KindOf(err) == restic.WrongPassword:
		return "", fmt.Errorf("the repository exists, but this machine has no key to it; use Join with its recovery code: %w", err)
	case err != nil && !missing:
		return "", err
	}

	// First of all, so that no interruption can leave backups running without
	// a code that works.
	if err := s.setConfirmed(false); err != nil {
		return "", err
	}
	if missing {
		// Stored first, so that an interruption cannot lock us out.
		if !stored {
			if err := s.Secrets.Set(secrets.RepoKey, daily); err != nil {
				return "", err
			}
		}
		if err := repo.Init(ctx); err != nil {
			return "", err
		}
	}
	for _, k := range keys {
		if k.User == recoveryUser && !k.Current {
			if err := repo.RemoveKey(ctx, k.ID); err != nil {
				return "", err
			}
		}
	}
	code = NewRecoveryCode()
	if err := repo.AddKey(ctx, recoveryUser, code); err != nil {
		return "", err
	}
	return code, nil
}

// Confirm checks that the code that the user typed opens the repository. After
// that, backups may run.
func (s *Setup) Confirm(ctx context.Context, typed string) error {
	if _, err := s.openWithCode(ctx, typed); err != nil {
		return err
	}
	return s.setConfirmed(true)
}

// Join gives this machine a daily key to a repository that exists, for example
// after the old machine was lost. After that, backups may run.
func (s *Setup) Join(ctx context.Context, code string) error {
	repo, err := s.openWithCode(ctx, code)
	if err != nil {
		return err
	}
	daily, err := s.Secrets.Get(secrets.RepoKey)
	if errors.Is(err, secrets.ErrNotFound) {
		daily = newDailyKey()
		// Stored first, so that the repository never has a key that we lost.
		err = s.Secrets.Set(secrets.RepoKey, daily)
	}
	if err != nil {
		return err
	}
	// A stored key that does not open the repository is one that an interrupted
	// Join did not add. It is used, not replaced, as it may open another one.
	_, err = listKeys(ctx, s.Repo(daily))
	if restic.KindOf(err) == restic.WrongPassword {
		err = repo.AddKey(ctx, dailyUser, daily)
	}
	if err != nil {
		return err
	}
	return s.setConfirmed(true)
}

// openWithCode returns the repository opened with the recovery code. Another
// key that opens it, such as the daily one, is refused: it would prove nothing
// about the code.
func (s *Setup) openWithCode(ctx context.Context, typed string) (*restic.Repo, error) {
	repo := s.Repo(NormalizeCode(typed))
	keys, err := listKeys(ctx, repo)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(keys, func(k restic.Key) bool { return k.Current && k.User == recoveryUser }) {
		return nil, &restic.Error{Kind: restic.WrongPassword, ExitCode: -1, Message: "this is a key to the repository, but not the recovery code"}
	}
	return repo, nil
}

// listKeys opens the repository and returns its keys. If it is locked, it tries
// once more after removing locks whose process is gone: an interrupted Begin can
// leave one, and no backup runs that would remove it.
func listKeys(ctx context.Context, repo *restic.Repo) ([]restic.Key, error) {
	keys, err := repo.Keys(ctx)
	if restic.KindOf(err) != restic.Locked {
		return keys, err
	}
	if err := repo.R.Run(ctx, nil, "unlock", "--json"); err != nil {
		return nil, err
	}
	return repo.Keys(ctx)
}

// setConfirmed saves whether backups may run. If that fails, they may not.
func (s *Setup) setConfirmed(confirmed bool) error {
	s.State.RecoveryConfirmed = confirmed
	err := s.State.Save(s.StatePath)
	if err != nil {
		s.State.RecoveryConfirmed = false
	}
	return err
}

// newDailyKey returns 256 random bits as hex.
func newDailyKey() string {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	return hex.EncodeToString(b)
}
