// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package secrets

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// fileStore keeps each secret in a file of its own in dir. protect and unprotect
// say how the content is encrypted on each system.
type fileStore struct{ dir string }

// Default returns this system's store, with its files in dir.
func Default(dir string) Store { return fileStore{dir} }

func (f fileStore) path(name string) string { return filepath.Join(f.dir, name) }

func (f fileStore) Get(name string) (string, error) {
	b, err := os.ReadFile(f.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNotFound
	} else if err != nil {
		return "", err
	}
	b, err = unprotect(b)
	if err != nil {
		return "", fmt.Errorf("read the secret in %s: %w", f.path(name), err)
	}
	return string(b), nil
}

func (f fileStore) Set(name, value string) error {
	b, err := protect([]byte(value))
	if err != nil {
		return fmt.Errorf("protect the secret %s: %w", name, err)
	}
	return atomicfile.Write(f.path(name), b, atomicfile.UserAndAdministrators)
}

func (f fileStore) Delete(name string) error {
	if err := os.Remove(f.path(name)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
