// SPDX-License-Identifier: MPL-2.0

// Package datadir is about the folder where Rootcellar keeps its own files: who may
// use it, which copy of the program does, and what another copy asks that one to do.
package datadir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Dir is the data folder.
type Dir string

// Default returns the usual data folder of this system.
func Default() (Dir, error) {
	if runtime.GOOS == "windows" {
		if base := os.Getenv("ProgramData"); base != "" {
			return Dir(filepath.Join(base, "Rootcellar")), nil
		}
		return "", errors.New("%ProgramData% is not set")
	}
	base, err := os.UserConfigDir() // ~/Library/Application Support on macOS
	return Dir(filepath.Join(base, "Rootcellar")), err
}

func (d Dir) path(name string) string { return filepath.Join(string(d), name) }

// The files and folders in it.
func (d Dir) Config() string  { return d.path("config.yaml") }
func (d Dir) State() string   { return d.path("state.json") }
func (d Dir) Secrets() string { return d.path("secrets") }
func (d Dir) SSH() string     { return d.path("ssh") }
func (d Dir) Restic() string  { return d.path("restic") }
func (d Dir) Cache() string   { return d.path("cache") }

// Create makes the folder if there is none, so that only the user can use it. On
// Windows, SYSTEM and Administrators can too. An empty one is limited in the same
// way. One with files in it is refused if others may have put them there.
func (d Dir) Create() error {
	if err := os.MkdirAll(filepath.Dir(string(d)), 0o755); err != nil {
		return err
	}
	if err := makePrivate(string(d)); !errors.Is(err, fs.ErrExist) {
		return err
	}
	entries, err := os.ReadDir(string(d))
	if err != nil {
		return err
	}
	return checkPrivate(string(d), len(entries) == 0)
}

// HeldError means that another copy of the program has the lock.
type HeldError struct {
	Command string // the one that it runs; may be empty
}

func (e *HeldError) Error() string {
	if e.Command == "" {
		return "another copy of Rootcellar is running"
	}
	return `another copy of Rootcellar is running ("rootcellar ` + e.Command + `")`
}

var errLocked = errors.New("locked")

const lockName = "lock"

// Lock makes this the only copy of the program that may change the state, until
// unlock is called or the process ends. command is what others are told. The error
// is a *HeldError if another copy has the lock.
func (d Dir) Lock(command string) (unlock func(), err error) {
	f, err := os.OpenFile(d.path(lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	// Holder has the lock for a moment, which must not stop anybody.
	for range 10 {
		if err = lockFile(f); !errors.Is(err, errLocked) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err == nil {
		if err = f.Truncate(0); err == nil {
			_, err = f.WriteAt([]byte(command), 0)
		}
	} else if errors.Is(err, errLocked) {
		err = &HeldError{readCommand(f)}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil // which also lets go of the lock
}

// Holder returns the command of the copy that has the lock, or "" if none has it.
func (d Dir) Holder() string {
	f, err := os.OpenFile(d.path(lockName), os.O_RDWR, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	if !errors.Is(lockFile(f), errLocked) {
		return ""
	}
	if command := readCommand(f); command != "" {
		return command
	}
	return "unknown"
}

func readCommand(f *os.File) string {
	b := make([]byte, 100)
	n, _ := f.ReadAt(b, 0) // io.EOF, as it is shorter
	return string(b[:n])
}
