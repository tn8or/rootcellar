// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/tn8or/rootcellar/internal/bucket"
	"github.com/tn8or/rootcellar/internal/config"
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

func (c *call) bucketTarget(p Place) (string, error) {
	host, name, path := strings.TrimSpace(p.Host), strings.TrimSpace(p.Bucket), strings.Trim(strings.TrimSpace(p.Path), "/")
	bad := func(text, do string) (string, error) { return "", &AppError{"bad-place", text, do} }
	if host == "" {
		return bad("The address of the storage is missing.", "The storage provider can tell you what it is.")
	}
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	u, err := url.Parse(host)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return bad("This is not the address of a storage.", "Copy it from the storage provider. It begins with https://.")
	}
	// Some providers show the address with the bucket.
	if inAddress := strings.Trim(u.Path, "/"); inAddress != "" {
		if name != "" && name != inAddress {
			return bad("The address has another bucket in it.", "Leave out what comes after the name of the storage.")
		}
		name = inAddress
	}
	if name == "" {
		return bad("The name of the bucket is missing.", "Make a bucket at the storage provider, and type its name here.")
	} else if strings.ContainsAny(name, `/\`) {
		return bad("This is not the name of a bucket.", "A folder in the bucket has its own field.")
	}
	u.Path = "/" + name + "/" + path
	return "s3:" + strings.TrimSuffix(u.String(), "/"), nil
}

// keepBucketKey stores the access key of the place p, which cfg has. If it is no bucket, one
// from before is removed.
func (c *call) keepBucketKey(cfg *config.Config, home string, p Place) error {
	s, err := c.newSession(cfg, home)
	if err != nil {
		return err
	}
	if !cfg.Target.IsBucket() {
		return s.secrets.Delete(secrets.BucketKey)
	}
	secret := p.Secret
	if secret == "" {
		if old, err := s.bucketKeys(); err == nil && old.ID == strings.TrimSpace(p.KeyID) {
			return nil
		} else if err != nil && !errors.Is(err, errNoBucketKey) {
			return err
		}
	}
	keys, err := bucket.NewKeys(p.KeyID, secret)
	if err != nil {
		return &AppError{"bad-place", sentence(err.Error()) + ".", "The storage provider shows both parts when the key is made. If you do not have them, make a new one."}
	}
	return s.secrets.Set(secrets.BucketKey, keys.Stored())
}
