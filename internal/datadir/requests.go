// SPDX-License-Identifier: MPL-2.0

package datadir

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A request is an empty file that asks the running copy to do something. Only its
// name says what, and only names that we know mean anything. A folder is given by
// its hash, so that a request can never add one.
const (
	requestPrefix = "request-"
	resumeRequest = requestPrefix + "resume-cleanup"
)

func backupRequest(folder string) string {
	hash := sha256.Sum256([]byte(folder))
	return requestPrefix + "backup-" + hex.EncodeToString(hash[:16])
}

// RequestBackup asks the running copy to back up the folder with this path in the
// configuration.
func (d Dir) RequestBackup(folder string) error { return d.request(backupRequest(folder)) }

// RequestResume asks the running copy to start the cleanup again.
func (d Dir) RequestResume() error { return d.request(resumeRequest) }

func (d Dir) request(name string) error {
	return os.WriteFile(d.path(name), nil, 0o600)
}

// TakeRequests removes all requests and returns what they ask for: which of the
// folders to back up, and whether to start the cleanup again. unknown has the names of
// the others.
func (d Dir) TakeRequests(folders []string) (backups []string, resume bool, unknown []string) {
	entries, _ := os.ReadDir(string(d))
	asked := map[string]bool{}
	for _, e := range entries {
		// One that cannot be removed would be done again and again.
		if strings.HasPrefix(e.Name(), requestPrefix) && os.Remove(filepath.Join(string(d), e.Name())) == nil {
			asked[e.Name()] = true
		}
	}
	for _, f := range folders {
		if asked[backupRequest(f)] {
			backups = append(backups, f)
			delete(asked, backupRequest(f))
		}
	}
	resume = asked[resumeRequest]
	delete(asked, resumeRequest)
	return backups, resume, slices.Sorted(maps.Keys(asked))
}
