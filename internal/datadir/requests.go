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

	resumeAnywayRequest  = resumeRequest + "-anyway"
	mailWorksRequest     = requestPrefix + "mail-works"
	withoutAccessRequest = requestPrefix + "without-access"
)

func backupRequest(folder string) string { return folderRequest("backup-", folder) }
func forgetRequest(folder string) string { return folderRequest("forget-", folder) }

func folderRequest(what, folder string) string {
	hash := sha256.Sum256([]byte(folder))
	return requestPrefix + what + hex.EncodeToString(hash[:16])
}

// RequestBackup asks the running copy to back up the folder with this path in the
// configuration.
func (d Dir) RequestBackup(folder string) error { return d.request(backupRequest(folder)) }

// BackupRequested tells whether the running copy has not yet seen a RequestBackup.
func (d Dir) BackupRequested(folder string) bool {
	_, err := os.Lstat(d.path(backupRequest(folder)))
	return err == nil
}

// RequestForget tells the running copy, or the next one, that the backups of the folder with this
// path are deleted, so that it must not go by when the last one was.
func (d Dir) RequestForget(folder string) error { return d.request(forgetRequest(folder)) }

// RequestResume asks the running copy to start the cleanup again, with anyway also if
// no check has shown that the damage is gone.
func (d Dir) RequestResume(anyway bool) error {
	if anyway {
		return d.request(resumeAnywayRequest)
	}
	return d.request(resumeRequest)
}

// RequestMailWorks tells the running copy that a test mail was sent.
func (d Dir) RequestMailWorks() error { return d.request(mailWorksRequest) }

// RequestWithoutAccess tells the running copy, or the next one, that the first backup is not to
// wait for Full Disk Access.
func (d Dir) RequestWithoutAccess() error { return d.request(withoutAccessRequest) }

// WithoutAccessRequested tells whether the running copy has not yet seen a RequestWithoutAccess.
func (d Dir) WithoutAccessRequested() bool {
	_, err := os.Lstat(d.path(withoutAccessRequest))
	return err == nil
}

func (d Dir) request(name string) error {
	return os.WriteFile(d.path(name), nil, 0o600)
}

// Requests is what other copies have asked for.
type Requests struct {
	Backups       []string // folders
	Forget        []string // folders whose backups are deleted
	Resume        bool     // the cleanup
	ResumeAnyway  bool     // the same, without a check that found nothing
	MailWorks     bool     // a test mail was sent
	WithoutAccess bool     // the first backup is not to wait for Full Disk Access
	Unknown       []string // the names of the others
}

// TakeRequests removes all requests and returns what they ask for. folders are those
// that can be backed up, and known those that the state has something about.
func (d Dir) TakeRequests(folders, known []string) Requests {
	entries, _ := os.ReadDir(string(d))
	asked := map[string]bool{}
	for _, e := range entries {
		// One that cannot be removed would be done again and again.
		if strings.HasPrefix(e.Name(), requestPrefix) && os.Remove(filepath.Join(string(d), e.Name())) == nil {
			asked[e.Name()] = true
		}
	}
	take := func(name string) bool {
		found := asked[name]
		delete(asked, name)
		return found
	}
	var r Requests
	for _, f := range folders {
		if take(backupRequest(f)) {
			r.Backups = append(r.Backups, f)
		}
	}
	for _, f := range known {
		if take(forgetRequest(f)) {
			r.Forget = append(r.Forget, f)
		}
	}
	r.Resume, r.ResumeAnyway = take(resumeRequest), take(resumeAnywayRequest)
	r.MailWorks = take(mailWorksRequest)
	r.WithoutAccess = take(withoutAccessRequest)
	r.Unknown = slices.Sorted(maps.Keys(asked))
	return r
}
