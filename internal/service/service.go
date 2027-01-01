// SPDX-License-Identifier: MPL-2.0

// Package service is the background job of the system, which runs Rootcellar with
// nobody starting it.
package service

import (
	"context"
	"errors"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
)

// HostedEnv is set to 1 for the program that the job runs, where the system can do that.
const HostedEnv = "ROOTCELLAR_HOSTED"

// ErrNotSupported is returned where Rootcellar cannot run in the background.
var ErrNotSupported = errors.New("running in the background is not available on this system yet")

// ErrNotAdministrator is why Check fails for a person who only needs another window.
var ErrNotAdministrator = errors.New("this needs an administrator")

// ErrNoApp is why Install failed if the app or program that was there is gone, and no other
// is in its place. The job cannot start then.
var ErrNoApp = errors.New("nothing is installed")

// Manager installs and controls the background job of this system.
type Manager interface {
	Check() error                                          // nil if Install can work: the right program, the right user
	Install(ctx context.Context, j Job) (Installed, error) // also replaces; does not start it
	Uninstall(ctx context.Context) error
	Start(ctx context.Context) error
	Stop(ctx context.Context) error // returns when it has stopped; no error if it did not run
	Query() (Status, error)
	// Copies finds the apps or programs that Install would use and replace. program is the one
	// to install on Windows; on a Mac, it is the app that runs. It changes nothing.
	Copies(program string) (Copies, error)
	// Report keeps a text about an install for the person who has started it with id, and who
	// may not be the one that runs it. Reported returns it. Only Windows needs them.
	Report(id, text string) error
	Reported(id string) (text string, err error)
}

// Status is how the job is. The rest is only known if it is installed.
type Status struct {
	Installed, Running bool
	Soon               bool   // it does not run yet, but the system starts it soon, as the computer has just started
	DataDir            string // as in Job
	App                string // the app, or program on Linux, that uninstall leaves in place; "" if there is none
	Folder             string // the folder with the program that uninstall removes; "" if there is none
	Lingers            bool   // the jobs of this user also run when they are not logged in; only on Linux
}

// Copies are the apps of Rootcellar on a Mac, or the programs on Windows.
type Copies struct {
	This   Copy
	Placed []Copy // where Install puts them, first the one that it tries to replace first
}

// Copy is one of them.
type Copy struct {
	Path    string
	Version string // as in Installed
	Same    bool   // it is This, and so it is not replaced
}

// Newer returns the newest copy that is newer than This, if an install would put This in
// its place or beside it.
func (c Copies) Newer() (newest Copy, found bool) {
	for _, p := range c.Placed {
		if p.Same {
			return Copy{}, false
		}
		if Newer(p.Version, c.This.Version) && (!found || Newer(p.Version, newest.Version)) {
			newest, found = p, true
		}
	}
	return newest, found
}

// Installed is what Install has put in place.
type Installed struct {
	Program string
	Version string // as in 0.1.42; "" if it is not known, as is the next one
	Before  string // the version that was there and is replaced; "" also if there was none
	Other   string // another copy of the app, which the job does not use; "" if there is none
	NoPath  error  // why the shell does not find the command rootcellar; not on macOS
	// OnlyLoggedIn is why the job does not run when the person is not logged in; only on Linux.
	OnlyLoggedIn error
}

// Job is what to install.
type Job struct {
	DataDir string // "" for the default
	// Approved is only for Windows: the only data folder that the job uses, and the person
	// who may start and stop it.
	Approved datadir.Approval
}

// pause waits for d, or until ctx ends.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
