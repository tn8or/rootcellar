// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"fmt"
	"runtime"

	"github.com/tn8or/rootcellar/internal/cloud"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
)

// cloudWarning is what would surprise a person who turns cloud_files on.
func (s *session) cloudWarning() string {
	switch {
	case runtime.GOOS == "windows":
		// Windows denies it to services, and it does not work from a shadow copy.
		return `The service cannot fetch them, and lists them as unreadable. Without the service, they
stay on the disk, and there must be room for all of them, as Rootcellar does not free
the space again yet.`
	case s.Cloud != nil:
		keep := s.cfg.CloudKeepFree
		if keep == 0 { // cloud_files is off
			keep = config.DefaultCloudKeepFree
		}
		return fmt.Sprintf(`They are fetched in portions, and the space is freed again when they are backed up.
Nothing is fetched that would leave less than %s free on this computer.`, wholeSize(keep))
	}
	return `They stay on the disk, and there must be room for all of them, as only Rootcellar.app
can free the space again.`
}

func wholeSize(bytes int64) string { return fmt.Sprintf("%d GB", bytes/1e9) }

// fetchesInPortions tells whether files that are only in the cloud are fetched by package
// cloud, and not by restic.
func (s *session) fetchesInPortions() bool { return s.cfg.CloudFiles && s.Cloud != nil }

// folderRepo also backs up what is only in the cloud, if fetcher is set.
type folderRepo struct {
	*restic.Repo
	fetcher *cloud.Fetcher
}

func (r folderRepo) Backup(ctx context.Context, folder string, excludes []string) (restic.BackupResult, error) {
	if r.fetcher == nil {
		return r.Repo.Backup(ctx, folder, excludes)
	}
	repo := *r.Repo
	repo.InPortions = true
	return r.fetcher.Backup(ctx, &repo, folder, excludes)
}

// cloudFacts tells how far the files of a folder are that are only in the cloud, in lines.
// runs tells whether its backup runs now, and uploading whether restic then works. ok is
// false if there is nothing to tell about.
func (s *session) cloudFacts(folder string, runs bool) (facts []string, uploading, ok bool) {
	if !s.fetchesInPortions() || s.isPhotos(folder) {
		return nil, true, false
	}
	r, ok := cloud.ReadReport(s.dir.Cloud(), folder)
	if !ok {
		return nil, true, false
	}
	facts, uploading = []string{}, true
	if r.Waiting > 0 {
		facts = append(facts, fmt.Sprintf("Only in the cloud, and not in the backup yet: %s (%s)", count(r.Waiting, "file"), size(r.Bytes)))
	}
	switch {
	case runs && !r.Ended && r.Doing != cloud.Uploading:
		uploading = false
		now := "Now: " + r.Doing
		if r.Fetched > 0 && r.Doing != cloud.Freeing {
			now += fmt.Sprintf(", %s so far", size(r.Fetched))
		}
		facts = append(facts, now)
	case !runs && r.Waiting > 0 && r.Waits == "space":
		facts = append(facts, fmt.Sprintf("Waiting for space: %s must stay free on this computer, and %s was free. The next backup tries again.", wholeSize(r.KeepFree), size(r.Free)))
	}
	return facts, uploading, true
}
