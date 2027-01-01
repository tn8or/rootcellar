// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package datadir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/tn8or/rootcellar/internal/account"
)

func makePrivate(path string) error { return os.Mkdir(path, 0o700) }

func checkPrivate(path string, empty bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if s, ok := info.Sys().(*syscall.Stat_t); ok && int(s.Uid) != os.Getuid() {
		return fmt.Errorf("the folder %s belongs to another user", path)
	}
	if empty {
		return os.Chmod(path, 0o700)
	}
	if info.Mode()&0o022 != 0 {
		return fmt.Errorf(`other users can change the files in %s; look at what is there, then run "chmod 700" on it`, path)
	}
	return nil
}

// Person returns the person who made the data folder, which is only known on Windows.
// Elsewhere it is the one who runs the program.
func (d Dir) Person() (account.Person, error) { return account.Current() }

// realPath returns the path of an open file without links in its folders. Whether the file
// itself is one only matters on Windows.
func realPath(f *os.File) (string, error) {
	name, err := filepath.Abs(f.Name())
	if err != nil {
		return "", err
	}
	if info, err := f.Stat(); err != nil {
		return "", err
	} else if info.IsDir() {
		return filepath.EvalSymlinks(name)
	}
	dir, err := filepath.EvalSymlinks(filepath.Dir(name))
	return filepath.Join(dir, filepath.Base(name)), err
}

func checkOwned(f *os.File, _ Approval) error { return checkPrivate(f.Name(), false) }

func lockFile(f *os.File) error { return flock(f, syscall.LOCK_EX) }

// probeLock gives errLocked if lockFile has locked the file. Two of these at a time do not
// see each other.
func probeLock(f *os.File) error { return flock(f, syscall.LOCK_SH) }

func flock(f *os.File, how int) error {
	err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errLocked
	}
	return err
}
