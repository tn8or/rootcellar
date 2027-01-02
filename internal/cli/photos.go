// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/cloud"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/restic"
)

const (
	// photosWord is what a person writes for the Photos library instead of a folder. App uses
	// it in place of the path too, as all other folders have a full one.
	photosWord = "photos"
	photosName = "The Photos library"
)

func (c *call) photosFolder() string { return photos.Folder(c.dir.Photos()) }

func (c *call) isPhotos(folder string) bool { return folder == c.photosFolder() }

// folderName is what a folder from the configuration is called.
func (c *call) folderName(folder string) string {
	if c.isPhotos(folder) {
		return photosName
	}
	return folder
}

// forApp is the path of a folder as the window gets it. The one that stands for the Photos
// library is an inner matter, so it becomes photosWord.
func (c *call) forApp(folder string) string {
	if c.isPhotos(folder) {
		return photosWord
	}
	return folder
}

// fromApp is the other way round.
func (c *call) fromApp(folder string) string {
	if folder == photosWord {
		return c.photosFolder()
	}
	return folder
}

// photosElsewhere is how the folder for the Photos library ends on any Mac, if its data
// folder is the usual one.
const photosElsewhere = "/Library/Application Support/Rootcellar/photos/library"

// backedUpForApp is forApp for a folder from a snapshot, which another computer may have made.
func (c *call) backedUpForApp(folder string) string {
	own, ok := itemIn(folder, c.photosFolder())
	if ok && own == itemPath(folder) || strings.HasSuffix(folder, photosElsewhere) {
		return photosWord
	}
	return folder
}

// withoutPhotosFolder is a technical text without the path of the folder for the Photos library.
func (c *call) withoutPhotosFolder(text string) string {
	folder := c.photosFolder()
	return strings.ReplaceAll(strings.ReplaceAll(text, folder+string(filepath.Separator), ""), folder, photosName)
}

// addPhotos adds the folder for the Photos library to those in cfg, so that it gets its
// times, problems and mails as they do. It is in the data folder, which leaveOut keeps out
// of all others.
func (c *call) addPhotos(cfg *config.Config) error {
	if cfg.Photos == nil {
		return nil
	}
	if c.Photos == nil {
		return errors.New("photos: only a Mac has a Photos library. Set enabled to false, or remove the setting")
	}
	cfg.Folders = append(cfg.Folders, config.Folder{Path: c.photosFolder(), Every: cfg.Photos.Every})
	return nil
}

// expandItem is expandHome for a folder or file that is backed up, which may be photosWord
// or something below it. A file in the current folder with that name needs "./".
func (c *call) expandItem(given string) (string, error) {
	first, rest, _ := strings.Cut(given, "/")
	if c.Photos != nil && first == photosWord {
		return filepath.Join(c.photosFolder(), filepath.FromSlash(path.Clean("/"+rest))), nil
	}
	return c.expandHome(given)
}

// photosTurn is how long the background job fetches photos before it looks whether another
// folder is due. The first time, all of them can take days.
const photosTurn = time.Hour

// repoWithPhotos does for the Photos library what restic cannot do alone.
type repoWithPhotos struct {
	folderRepo
	library *photos.Library
}

// withPhotos returns what the engine uses as the repository. repo may be nil.
func (s *session) withPhotos(plain *restic.Repo) engine.Repo {
	if plain == nil {
		return plain
	}
	repo := folderRepo{Repo: plain}
	if s.fetchesInPortions() {
		repo.fetcher = &cloud.Fetcher{Dir: s.dir.Cloud(), KeepFree: s.cfg.CloudKeepFree, Turn: s.photosTurn, Open: s.Cloud, Now: time.Now}
	}
	dir := s.dir.Photos()
	library := &photos.Library{Dir: dir, Now: time.Now}
	if set := s.cfg.Photos; set != nil {
		library.Portion, library.KeepFree, library.Turn = set.Portion, set.KeepFree, s.photosTurn
		library.Open = func(ctx context.Context) (photos.Source, error) { return s.Photos(ctx, dir) }
	} else if _, err := os.Stat(dir); err != nil {
		return repo // also if it was turned off, its snapshots must not be removed too early
	}
	return repoWithPhotos{repo, library}
}

func (r repoWithPhotos) Backup(ctx context.Context, folder string, excludes []string) (restic.BackupResult, error) {
	if folder == photos.Folder(r.library.Dir) {
		return r.library.Backup(ctx, r.Repo) // all of it, so no exclude rules
	}
	return r.folderRepo.Backup(ctx, folder, excludes)
}

func (r repoWithPhotos) Forget(ctx context.Context, keepAllDays, keepMonthly int) error {
	keep, err := r.library.KeepSnapshots(ctx, r.Repo)
	if err != nil {
		return err
	}
	if keep {
		return r.Repo.ForgetExcept(ctx, photos.Folder(r.library.Dir), keepAllDays, keepMonthly)
	}
	return r.Repo.Forget(ctx, keepAllDays, keepMonthly)
}

// Restore also compares a photo with what was fetched, as the trial restore has no original
// to compare it with.
func (r repoWithPhotos) Restore(ctx context.Context, snapshotID, item, targetDir string) error {
	if err := r.Repo.Restore(ctx, snapshotID, item, targetDir); err != nil {
		return err
	}
	want := r.library.Checksum(snapshotID, item)
	if want == "" {
		return nil
	}
	got, err := photos.Sum(filepath.Join(targetDir, path.Base(item)))
	if err != nil || got == want {
		return err
	}
	return &restic.Error{Kind: restic.Damaged, ExitCode: -1, WrongData: true,
		Message: fmt.Sprintf("%s in the snapshot %s is not as it was when it was fetched from Photos", item, snapshotID)}
}

// photosWaitForSpace tells whether the newest backup of the photos ended well, but for a lack
// of space to fetch the rest.
func (c *call) photosWaitForSpace() bool {
	r, ok := photos.ReadReport(c.dir.Photos())
	return ok && r.Ended && r.Waits == "space"
}

// sayPhotos tells how far the backup of the Photos library is. uploading tells whether
// restic works on it now, and not only what it said about the portion before.
func (c *call) sayPhotos(runs bool, now time.Time) (uploading bool) {
	r, ok := photos.ReadReport(c.dir.Photos())
	if !ok {
		return false
	}
	if r.Total > 0 {
		c.say("  %s", photosSaved(r))
	}
	if r.Failed > 0 {
		for _, line := range photosFailed(r) {
			c.say("  %s", line)
		}
	}
	if r.Gone > 0 {
		c.say("  %s", photosGone(r))
	}
	if runs && !r.Ended {
		c.say("  Now: %s", r.Doing)
		if r.Fetched > 0 {
			c.say("  Fetched this time: %s", size(r.Fetched))
		}
	}
	if r.Space.Free > 0 {
		c.say("  Free on this Mac %s: %s, or %s with what macOS says it can remove by itself", lastTime(r.At, now), size(r.Space.Free), size(r.Space.Usable))
	}
	if !runs && r.Waits == "space" {
		c.say("  %s\n  %s\n  free some on this Mac, or set a lower keep_free for photos in the configuration", photosWait(r), photosSafe)
	}
	return uploads(r)
}

func uploads(r photos.Report) bool { return !r.Ended && r.Doing == photos.Uploading }

// What both status and the window tell about the photos.

// photosFailed says which photos could not be fetched, and why.
func photosFailed(r photos.Report) []string {
	lines := []string{fmt.Sprintf("Could not be fetched: %d", r.Failed)}
	for _, why := range r.WhyFailed {
		lines = append(lines, "- "+alert.Clean(why))
	}
	if more := r.Failed - len(r.WhyFailed); more > 0 && len(r.WhyFailed) > 0 {
		lines = append(lines, fmt.Sprintf("- and %d more", more))
	}
	return lines
}
func photosSaved(r photos.Report) string {
	return fmt.Sprintf("In the backup: %d of %d photos and videos (%s)", r.Saved, r.Total, size(r.Bytes))
}

// photosSoFar is photosSaved for a page that does not tell more.
func (c *call) photosSoFar() string {
	switch r, ok := photos.ReadReport(c.dir.Photos()); {
	case !ok: // it is written as soon as a backup of the photos begins
		return "Nothing of it is in the backup yet."
	case r.Total == 0:
		return "It is not known yet how much of it is in the backup."
	default:
		return photosSaved(r) + "."
	}
}

func photosGone(r photos.Report) string {
	return fmt.Sprintf("No longer in Photos: %d. New backups leave them out 30 days after they disappeared", r.Gone)
}

func photosWait(r photos.Report) string {
	return fmt.Sprintf("Waiting for space: it fetches more when over %s is free, and looks about once an hour.", size(r.KeepFree))
}

const photosSafe = "What is fetched is safe in the backup. macOS may free some space by itself. To go on sooner,"

// photosFacts is sayPhotos for the window, which has the files that failed in another place.
func (c *call) photosFacts(runs bool) (facts []string, uploading bool) {
	facts = []string{}
	r, ok := photos.ReadReport(c.dir.Photos())
	if !ok {
		return facts, false
	}
	if r.Total > 0 {
		facts = append(facts, photosSaved(r))
	}
	if r.Failed > 0 {
		facts = append(facts, photosFailed(r)...)
	}
	if r.Gone > 0 {
		facts = append(facts, photosGone(r))
	}
	if runs && !r.Ended {
		facts = append(facts, "Now: "+r.Doing)
	} else if !runs && r.Waits == "space" {
		facts = append(facts, photosWait(r)+" "+photosSafe+" free some on this Mac, or set a lower limit on the page "+changePage)
	}
	return facts, uploads(r)
}

// photosNote tells that the Photos library is not backed up, or is "" if that is not so, or
// there is none.
func (s *session) photosNote() string {
	if s.Photos == nil || s.cfg.Photos != nil {
		return ""
	}
	// It can have another name, such as one in the language of the person.
	if found, _ := filepath.Glob(filepath.Join(s.home, "Pictures", "*.photoslibrary")); len(found) == 0 {
		return ""
	}
	return `The Photos library is not backed up as such. If this Mac has "Optimize Mac Storage" turned
on, most originals are only in iCloud, and not in the backups of your folders either. To
back them up, set enabled to true under photos in the configuration.`
}
