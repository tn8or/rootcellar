// SPDX-License-Identifier: MPL-2.0

// Package atomicfile replaces files so that a crash leaves either the old or the
// new content, and limits who can read them.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write replaces the file at path, or creates it and its folder, with mode 0600.
// restrict, which may be nil, limits the access on Windows, where the mode does
// not: UserOnly or UserAndAdministrators.
func Write(path string, data []byte, restrict func(path string) error) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file with mode 0600.
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	// Restricted while still empty, so that others can never read it.
	if restrict != nil {
		if err := restrict(tmp.Name()); err != nil {
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replace(tmp.Name(), path); err != nil {
		return err
	}
	// Makes the rename itself survive a power cut. Windows and some file systems
	// cannot do this, and the file is in place anyway.
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// Replace is Write for a file of the person, which must be there. It keeps who can read and
// change it, and if path is a link, it replaces the file that it leads to. Outside Windows, only
// the mode is kept: the file gets the owner who replaces it, and no access list that somebody has
// set on it.
func Replace(path string, data []byte) error {
	info, err := os.Lstat(path)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		path, err = filepath.EvalSymlinks(path)
	}
	if err != nil {
		return err
	}
	return Write(path, data, func(tmp string) error { return copyRights(path, tmp) })
}

// Read reads a file that Write may replace at the same time.
func Read(path string) ([]byte, error) { return read(path) }
