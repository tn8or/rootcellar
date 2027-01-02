// SPDX-License-Identifier: MPL-2.0

// Package secrets keeps passwords where the operating system protects them.
package secrets

import "errors"

// The names of our secrets.
const (
	RepoKey      = "repo-key"
	SMTPPassword = "smtp-password"
	BucketKey    = "bucket-key" // both parts of the access key, as from bucket.Keys.Stored
)

// ErrNotFound means that no secret has the name.
var ErrNotFound = errors.New("the secret is not stored")

// Store keeps secrets by name. Its errors never hold a secret.
type Store interface {
	Get(name string) (string, error) // ErrNotFound if there is none
	Set(name, value string) error    // replaces an earlier value
	Delete(name string) error        // not an error if there is none
}
