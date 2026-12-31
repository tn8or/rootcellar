// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/service"
)

// shareLimit is how long the background job waits for a share to open when it starts.
const shareLimit = 20 * time.Second

const shareAdvice = "What to do: The background job opens a share as this computer, and not as you. Let the server allow that, or use a disk in this computer or a server with SFTP instead."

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

// checkDrives refuses a folder or target on a drive letter that only the person with the
// ID user sees, as the background job would not find it.
func (s *session) checkDrives(user string) error {
	unshared := s.unshared
	if unshared == nil {
		unshared = service.Unshared
	}
	places := folderPaths(s.cfg.Folders)
	if s.cfg.Target.Host == "" {
		places = append(places, s.cfg.Target.Path)
	}
	for _, path := range places {
		better, found := unshared(path, user)
		if !found {
			continue
		}
		if better == "" {
			better = `its full name, as in \\server\share\folder,`
		}
		return fmt.Errorf("the background job cannot open %s, as only you see that drive. Write %s instead in %s, and run this again. Nothing was changed", path, better, s.dir.Config())
	}
	return nil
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
