// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tn8or/rootcellar/internal/paths"
)

// Approval is the setup that an administrator has let the service on Windows use. The
// service has more rights than the person who can change the data folder, so it uses no other.
type Approval struct {
	Folder string // the data folder, without links
	Person string // the SID of the person who made it; "" if that is not known
}

// Approve returns the approval of this data folder, if the service can use it. person is
// the SID from Person, or "".
func (d Dir) Approve(person string) (Approval, error) {
	info, err := os.Lstat(string(d))
	if err != nil {
		return Approval{}, err
	}
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return Approval{}, fmt.Errorf("the data folder %s is a link. Use the folder that it leads to, with --data-dir", d)
	}
	f, err := os.Open(string(d))
	if err != nil {
		return Approval{}, err
	}
	defer f.Close()
	real, err := realPath(f)
	if err != nil {
		return Approval{}, err
	}
	if strings.HasPrefix(real, `\\`) {
		return Approval{}, fmt.Errorf("the data folder %s is on the network. It must be on a disk in this computer", d)
	}
	a := Approval{Folder: real, Person: person}
	root, err := a.Open()
	if err != nil && person == "" {
		return Approval{}, fmt.Errorf("it is not known which person made this setup, and %w", err)
	} else if err != nil {
		return Approval{}, err
	}
	return a, root.Close()
}

var errNotApproved = errors.New(`an administrator must look at it, and run "rootcellar install" again if it is right`)

// Open opens the data folder, if it is still the one that was approved. What is done in
// the returned folder stays there, whatever happens to its path.
func (a Approval) Open() (*os.Root, error) {
	if !filepath.IsAbs(a.Folder) {
		return nil, fmt.Errorf("no data folder is approved for the background job: %w", errNotApproved)
	}
	root, err := os.OpenRoot(a.Folder)
	if err != nil {
		return nil, err
	}
	if err := a.check(root); err != nil {
		root.Close()
		return nil, fmt.Errorf("the background job does not use the data folder, as %w: %w", err, errNotApproved)
	}
	return root, nil
}

func (a Approval) check(root *os.Root) error {
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	real, err := realPath(f)
	if err != nil {
		return err
	}
	if !paths.Same(real, a.Folder) {
		return fmt.Errorf("%s now leads to %s", a.Folder, real)
	}
	return checkOwned(f, a)
}

// Lock is Dir.Lock for the data folder that Open has returned.
func (a Approval) Lock(root *os.Root, command string) (*Lock, error) {
	f, err := openLock(root, a.Folder)
	if err != nil {
		return nil, err
	}
	return takeLock(f, command)
}
