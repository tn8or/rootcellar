// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/tn8or/rootcellar/internal/bucket"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
)

var errNoBucketKey = errors.New(`the access key of the bucket for the backups is not stored on this computer. Run "rootcellar setup --bucket-key"`)

// bucketKeys returns the stored access key. The error is errNoBucketKey if there is none.
func (s *session) bucketKeys() (bucket.Keys, error) {
	stored, err := s.secrets.Get(secrets.BucketKey)
	if errors.Is(err, secrets.ErrNotFound) {
		return bucket.Keys{}, errNoBucketKey
	} else if err != nil {
		return bucket.Keys{}, fmt.Errorf("the access key of the bucket: %w", err)
	}
	keys, err := bucket.ParseKeys(stored)
	if err != nil {
		return bucket.Keys{}, errNoBucketKey
	}
	return keys, nil
}

// askBucketKey asks for the access key if there is none, or for a new one with --bucket-key. It
// is stored when the storage accepts it.
func (s *session) askBucketKey() error {
	old, err := s.bucketKeys()
	if err != nil && !errors.Is(err, errNoBucketKey) {
		return err
	}
	has := err == nil
	if has && !s.bucketKey {
		return s.tryBucket(old)
	}
	t := s.cfg.Target
	s.say("The storage %s gives an access key for the bucket %s. It has two parts.\nThe key must be allowed to read and write objects, and should be for this bucket only.\n", t.Host, t.Bucket)
	for left := codeTries - 1; ; left-- {
		id, err := s.person.ask(s.ctx, "The access key ID: ")
		if err != nil {
			return err
		}
		if strings.TrimSpace(id) == "" && has {
			s.say("No access key was given, so the old one is kept.")
			return s.tryBucket(old)
		}
		secret, err := s.person.askSecret(s.ctx, "The secret access key: ")
		if err != nil {
			return err
		}
		keys, err := bucket.NewKeys(id, secret)
		if err == nil {
			if err = s.tryBucket(keys); err == nil {
				return s.secrets.Set(secrets.BucketKey, keys.Stored())
			} else if restic.KindOf(err) != restic.KeyRejected {
				return err
			}
			err = errors.New("the storage does not accept this access key")
		}
		if left == 0 {
			return fmt.Errorf("%w. Run the command again to start over", err)
		}
		s.say("%s. You can try %s more.", capital(err.Error()), count(left, "time"))
	}
}

// tryBucket asks the storage if keys open the bucket.
func (s *session) tryBucket(keys bucket.Keys) error {
	err := bucket.Check(s.ctx, s.cfg.Target, keys)
	if restic.KindOf(err) == restic.NoBucket && !s.state.RecoveryConfirmed {
		return notedError{err, "What to do: Make the bucket at the storage provider, or correct its name in\n" + s.dir.Config() + "."}
	}
	return err
}

// keepsBackups tells that nothing is deleted because of a rule of the storage, or is "".
func (s *session) keepsBackups() string {
	if len(s.state.TargetKeeps) == 0 {
		return ""
	}
	return "The storage has a rule against deletion, so old backups are kept, and take up space, until the rule is taken away."
}
