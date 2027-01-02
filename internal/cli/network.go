// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
)

// shareLimit is how long the background job waits for a share to open when it starts.
const shareLimit = 20 * time.Second

const shareAdvice = "What to do: The background job opens a share as this computer, and not as you. Let the server allow that, or use a server with SFTP instead."

// isShare tells whether path is on a network share, as Windows writes it. Tests replace it.
var isShare = func(path string) bool {
	if local, ok := strings.CutPrefix(path, `\\?\`); ok {
		return strings.HasPrefix(strings.ToUpper(local), `UNC\`)
	}
	return strings.HasPrefix(path, `\\`) && !strings.HasPrefix(path, `\\.\`)
}

// sharedFolders returns the folders to back up that are on a network share.
func (s *session) sharedFolders() []string {
	var shares []string
	for _, path := range folderPaths(s.cfg.Folders) {
		if isShare(path) {
			shares = append(shares, path)
		}
	}
	return shares
}

// shares is sharedFolders with the target.
func (s *session) shares() []string {
	shares := s.sharedFolders()
	if t := s.cfg.Target; t.Host == "" && isShare(t.Path) {
		shares = append(shares, t.Path)
	}
	return shares
}

// checkDrives refuses a folder, a target or a data folder on a drive letter that only the
// person with the ID user sees, as the background job would not find it.
func (s *session) checkDrives(user string) error {
	unshared := s.unshared
	if unshared == nil {
		unshared = service.Unshared
	}
	if better, found := unshared(string(s.dir), user); found {
		if better == "" {
			better = "a folder on a disk in this computer"
		}
		return fmt.Errorf("the background job cannot open the data folder %s, as that drive is not there or only you see it. Use --data-dir with %s instead. Nothing was changed", s.dir, better)
	}
	places := folderPaths(s.cfg.Folders)
	if s.cfg.Target.Host == "" {
		places = append(places, s.cfg.Target.Path)
	}
	return s.checkPlaces(places, user)
}

// checkPlaces is checkDrives for these folders only.
func (s *session) checkPlaces(places []string, user string) error {
	unshared := s.unshared
	if unshared == nil {
		unshared = service.Unshared
	}
	for _, path := range places {
		better, found := unshared(path, user)
		if !found {
			continue
		}
		return &driveError{path, better, s.dir.Config()}
	}
	return nil
}

// driveError means that a folder or target is on a drive letter that only the person sees.
// better is its full name, or "" if that is not known.
type driveError struct{ path, better, config string }

func (e *driveError) Error() string {
	if e.better == "" {
		return fmt.Sprintf(`%s. If it is a disk, connect it. If it is on the network, write its full name, as in \\server\share\folder, instead in %s. Run this again after that. Nothing was changed`, e.what(), e.config)
	}
	return fmt.Sprintf("%s. Write %s instead in %s, and run this again. Nothing was changed", e.what(), e.better, e.config)
}

func (e *driveError) what() string {
	if e.better == "" {
		return "the background job cannot open " + e.path + ", as that drive is not there or only you see it"
	}
	return "the background job cannot open " + e.path + ", as only you see that drive"
}

// inWindow returns what to do in the window, where there is nothing to run again.
func (e *driveError) inWindow() string {
	if e.better == "" {
		return "If it is a disk, connect it. If it is on the network, press Add a folder again, and choose it under Network."
	}
	return "Press Add a folder again, and choose it under Network: " + e.better
}

// checkSafety refuses a target where the background job could be made to do harm.
func (c *call) checkSafety(target string) error {
	if c.CheckTarget != nil {
		return c.CheckTarget(target)
	}
	return datadir.CheckTarget(target)
}

// targetIsSafe is checkSafety before restic runs in the background job. The error is
// fs.ErrNotExist if the target is not there. A share may take long to answer.
func (s *session) targetIsSafe(ctx context.Context) error {
	checked := make(chan error, 1)
	go func() { checked <- s.checkSafety(s.cfg.Target.Path) }()
	select {
	case err := <-checked:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func openFolder(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Stat()
	return err
}

// closedShares opens all paths at the same time, and returns those that do not open within
// limit, with the reason.
func closedShares(ctx context.Context, paths []string, limit time.Duration, open func(string) error) map[string]error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	type answer struct {
		path string
		err  error
	}
	answers := make(chan answer, len(paths)) // for those that come too late
	closed := map[string]error{}
	for _, path := range paths {
		closed[path] = errors.New("there was no answer")
		go func() { answers <- answer{path, open(path)} }()
	}
	for range paths {
		select {
		case a := <-answers:
			if a.err != nil {
				closed[a.path] = a.err
			} else {
				delete(closed, a.path)
			}
		case <-ctx.Done():
			return closed
		}
	}
	return closed
}
