// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/restic"
)

// Repo is what is needed from restic.Repo.
type Repo interface {
	BackupWith(ctx context.Context, folder string, excludes []string, options ...string) (restic.BackupResult, error)
	Snapshots(ctx context.Context, folder string) ([]restic.Snapshot, error)
	List(ctx context.Context, snapshotID string) ([]restic.Node, error)
	RemoveSnapshot(ctx context.Context, id string) error
}

// Library is the staging folder of a Photos library.
type Library struct {
	Dir      string // holds everything that this package writes
	Portion  int64  // how many bytes to fetch between two backups
	KeepFree int64  // nothing is fetched when less than this is free
	// Turn is how long a Backup fetches before it ends, so that other folders get their
	// turn too. BackupResult.More then tells that it can go on at once. Zero is no limit.
	Turn time.Duration
	Open func(ctx context.Context) (Source, error)
	Now  func() time.Time
}

const (
	// keepGone is how long a photo that is no longer in Photos stays in new backups. It is
	// as long as Photos keeps what was deleted. If the library is not itself for a while,
	// such as when iCloud is turned off and on, nothing has to be fetched again.
	keepGone = 30 * 24 * time.Hour

	fetchers       = 4   // assets that are fetched at the same time
	worthIt        = 1e9 // how many bytes above KeepFree make another round worth a snapshot
	mostCloudFails = 8   // in a row, before it counts as having no connection
	answerWait     = 10 * time.Minute
	saveEvery      = time.Minute
)

// run is one call of Backup.
type run struct {
	*Library
	repo    Repo
	source  Source
	j       *journal
	report  Report
	result  restic.BackupResult
	listed  []Asset
	started time.Time
}

// over tells whether others should get their turn.
func (r *run) over() bool { return r.Turn > 0 && r.Now().Sub(r.started) >= r.Turn }

// notDone is an error that says what the newest backup lacks.
func notDone(kind restic.Kind, format string, args ...any) error {
	return &restic.Error{Kind: kind, ExitCode: -1, Message: fmt.Sprintf(format, args...)}
}

// Backup fetches what is not in the backups yet and backs it up, until nothing is missing or
// something is in the way. It always makes at least one snapshot, unless that fails. What
// could not be fetched for a reason of its own is in Unreadable.
//
// An error of the kind PhotosIncomplete means that all is well but not all photos are in the
// newest snapshot, and that it can go on later.
func (l *Library) Backup(ctx context.Context, repo Repo) (result restic.BackupResult, err error) {
	if os.Geteuid() == 0 { // who can read the placeholders
		return result, notDone(restic.PhotosRefused, "the Photos library cannot be backed up by the administrator root, only by the person whose library it is")
	}
	if err := os.MkdirAll(l.Dir, 0o700); err != nil {
		return result, err
	}
	r := &run{Library: l, repo: repo, started: l.Now()}
	r.report, _ = ReadReport(l.Dir) // the numbers, until there are new ones
	r.report.Started, r.report.Ended, r.report.Fetched, r.report.KeepFree, r.report.Waits = r.started, false, 0, l.KeepFree, ""
	defer func() {
		r.report.Ended = true
		r.tell("")
	}()
	r.tell("Looking for new photos")
	if r.source, err = l.Open(ctx); err != nil {
		return result, err
	}
	defer r.source.Close()
	if err := r.authorize(ctx); err != nil {
		return result, err
	}
	if err := r.load(ctx); err != nil {
		return result, err
	}
	if err := r.list(ctx); err != nil {
		return result, err
	}
	err = r.sync(ctx)
	if ctx.Err() != nil {
		return restic.BackupResult{}, ctx.Err()
	}
	return r.result, err
}

func (r *run) authorize(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, answerWait)
	defer cancel()
	err := r.source.Authorize(ctx)
	switch {
	case errors.Is(err, ErrRefused):
		return notDone(restic.PhotosRefused, "%v", err)
	case err != nil && ctx.Err() == context.DeadlineExceeded:
		return notDone(restic.PhotosRefused, "%v", ErrNoAnswer)
	}
	return err
}

// load reads the journal and makes it agree with the folders and the repository.
func (r *run) load(ctx context.Context) (err error) {
	fresh := false
	if r.j, fresh, err = loadJournal(r.journalPath()); err != nil {
		log.Printf("photos: %v. Everything is fetched again", err)
		if err := os.Rename(r.journalPath(), r.journalPath()+".damaged"); err != nil {
			return err
		}
		r.j, fresh = newJournal(), true
	}
	known := len(r.j.Files)
	if err := r.tidy(); err != nil {
		return err
	}
	snapshots, err := r.repo.Snapshots(ctx, r.folder())
	if err != nil {
		return err
	}
	r.j.Bad = slices.DeleteFunc(r.j.Bad, func(id string) bool {
		return !slices.ContainsFunc(snapshots, func(s restic.Snapshot) bool { return s.ID == id })
	})
	if err := r.removeBad(ctx); err != nil {
		return err
	}
	if len(snapshots) == 0 {
		// Other backups than before. What was fetched but not saved is still good.
		for name, f := range r.j.Files {
			if f.Saved {
				r.j.forget(name)
				if err := r.remove(name); err != nil {
					return err
				}
			}
		}
		r.j.Good, r.j.Incomplete = "", false
	} else if fresh || len(r.j.Files) < known {
		r.j.Incomplete = true
	}
	return r.save()
}

// removeBad removes the snapshots that lack files. If a rule of the storage keeps them, it goes
// on without that, as the next backup has all files, and they are removed when the rule is gone.
func (r *run) removeBad(ctx context.Context) error {
	for len(r.j.Bad) > 0 {
		if err := r.repo.RemoveSnapshot(ctx, r.j.Bad[0]); restic.KindOf(err) == restic.KeptByTarget {
			log.Printf("photos: the snapshot %s is kept: %v", r.j.Bad[0], err)
			return nil
		} else if err != nil {
			return err
		}
		r.j.Bad = r.j.Bad[1:]
		if err := r.save(); err != nil {
			return err
		}
	}
	return nil
}

// list asks the library what it has, and notes what is gone.
func (r *run) list(ctx context.Context) (err error) {
	if r.listed, err = r.source.Assets(ctx); err != nil {
		return err
	}
	if len(r.listed) == 0 && len(r.j.Assets) > 0 {
		return notDone(restic.PhotosIncomplete, "Photos shows an empty library, but there are photos in the backups. Nothing was changed. If you have turned off iCloud Photos, turn it on again")
	}
	here := map[string]bool{}
	var unknown []string
	for _, a := range r.listed {
		here[a.ID] = true
		if r.j.Assets[a.ID] == nil {
			unknown = append(unknown, a.ID)
		}
	}
	now := r.Now()
	gone := map[string]string{} // ID in the journal, by cloud ID
	for id, a := range r.j.Assets {
		if here[id] {
			a.Gone = time.Time{}
			continue
		}
		if a.Gone.IsZero() || a.Gone.After(now) {
			a.Gone = now
		}
		if a.Cloud != "" {
			gone[a.Cloud] = id
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	cloud, err := r.source.CloudIDs(ctx, unknown)
	if err != nil {
		return err
	}
	files := r.j.filesOf()
	for _, id := range unknown {
		a := &assetState{Cloud: cloud[id]}
		if old, ok := gone[a.Cloud]; ok && a.Cloud != "" { // the library gave it a new ID
			a = r.j.Assets[old]
			a.Gone = time.Time{}
			delete(r.j.Assets, old)
			delete(gone, a.Cloud)
			for _, name := range files[old] {
				r.j.Files[name].Asset = id
			}
		}
		r.j.Assets[id] = a
	}
	return nil
}

// missing returns the assets that are not fully fetched, newest first. Those that failed
// before come last, so that they hold nothing up.
func (r *run) missing() []Asset {
	var missing []Asset
	for _, a := range r.listed {
		if s := r.j.Assets[a.ID]; !s.Modified.Equal(a.Modified) || s.Modified.IsZero() {
			missing = append(missing, a)
		}
	}
	slices.SortStableFunc(missing, func(a, b Asset) int {
		failed := func(a Asset) int {
			if r.j.Assets[a.ID].Problem != "" {
				return 1
			}
			return 0
		}
		return cmp.Or(failed(a)-failed(b), b.Created.Compare(a.Created), cmp.Compare(a.ID, b.ID))
	})
	return missing
}

func (r *run) sync(ctx context.Context) error {
	if err := r.dropGone(); err != nil {
		return err
	}
	lost := 0 // how often a snapshot lacked files
	todo := r.missing()
	for {
		r.count()
		before := r.report.Fetched
		var stopped error
		todo, stopped = r.fetch(ctx, todo)
		if err := errors.Join(r.save(), ctx.Err()); err != nil {
			return err
		}
		if stopped != nil && !errors.Is(stopped, ErrNoSpace) && !errors.Is(stopped, ErrNoCloud) {
			// What was fetched is backed up first, unless that is why.
			if _, err := r.backup(ctx); err != nil {
				return errors.Join(stopped, err)
			}
			if errors.Is(stopped, ErrRefused) {
				return notDone(restic.PhotosRefused, "%v", stopped)
			}
			return stopped
		}
		whole, err := r.backup(ctx)
		if err != nil {
			return err
		}
		if !whole {
			if lost++; lost > 1 {
				return notDone(restic.PhotosIncomplete, "the newest backup of the photos lacked files twice, so it is not used. The older ones are kept")
			}
			todo = r.missing()
			continue
		}
		r.count()
		if errors.Is(stopped, ErrNoSpace) && r.report.Fetched > before && r.room(ctx, r.KeepFree+min(r.Portion, worthIt)) == nil {
			stopped = nil // as the files that took the space are empty now
		}
		switch {
		case stopped != nil:
			return r.waits(stopped)
		case len(todo) > 0 && r.over():
			r.result.More = true
			return nil
		case len(todo) > 0:
			continue
		}
		r.unreadable()
		if len(r.result.Unreadable) == 0 && r.j.Incomplete {
			r.j.Incomplete = false
			return r.save()
		}
		return nil
	}
}

// waits says why not all is fetched yet.
func (r *run) waits(why error) error {
	have := fmt.Sprintf("%d of %d photos and videos are in the backup", r.report.Saved, r.report.Total)
	if errors.Is(why, ErrNoSpace) {
		r.report.Waits = "space"
		return notDone(restic.PhotosIncomplete, "%s. To fetch the rest from iCloud, more than %s must be free on this computer, as keep_free says, and %s is", have, size(r.KeepFree), size(r.report.Space.Free))
	}
	r.report.Waits = "iCloud"
	return notDone(restic.PhotosIncomplete, "%s. The rest cannot be fetched now: %v", have, why)
}

func size(bytes int64) string { return fmt.Sprintf("%.1f GB", float64(bytes)/1e9) }

// unreadable puts the assets that could not be fetched in the result.
func (r *run) unreadable() {
	for _, a := range r.listed {
		if s := r.j.Assets[a.ID]; s.Problem != "" {
			r.result.Unreadable = append(r.result.Unreadable, restic.FileError{Path: filepath.Join(r.folder(), "a photo or video "+a.from()), Message: s.Problem})
		}
	}
}

// from tells a person which asset it is, as well as its time can.
func (a Asset) from() string {
	if a.Created.IsZero() {
		return "without a date"
	}
	return "from " + a.Created.Local().Format("2006-01-02 15.04.05")
}

// dropGone removes what has been gone from Photos for long. The older snapshots keep it as
// long as any other deleted file.
func (r *run) dropGone() error {
	files := r.j.filesOf()
	for id, a := range r.j.Assets {
		if a.Gone.IsZero() || r.Now().Sub(a.Gone) < keepGone {
			continue
		}
		for _, name := range files[id] {
			if err := r.remove(name); err != nil {
				return err
			}
		}
		delete(r.j.Assets, id)
	}
	return r.save()
}

// fetchedAsset is what one fetcher got.
type fetchedAsset struct {
	asset Asset
	files map[string]*file // new ones, by path; each is in the work folder as temp says
	temp  map[string]string
	all   []string // the paths of everything that the asset has
	err   error
}

// fetch fetches assets until a portion is full. It returns those that are left. The error
// is why no more can be fetched now.
func (r *run) fetch(ctx context.Context, todo []Asset) (left []Asset, stopped error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	of := r.j.filesOf()
	results := make(chan fetchedAsset)
	running, next, serial, cloudFails := 0, 0, 0, 0
	var bytes int64
	for _, f := range r.j.Files { // from before a crash
		if !f.Saved {
			bytes += f.Size
		}
	}
	saved := r.Now()
	for {
		for stopped == nil && ctx.Err() == nil && running < fetchers && next < len(todo) && bytes < r.Portion && !r.over() {
			if stopped = r.room(ctx, r.KeepFree); stopped != nil {
				break
			}
			a := todo[next]
			next++
			running++
			serial++
			have := map[string]*file{}
			for _, name := range of[a.ID] {
				have[name] = r.j.Files[name]
			}
			key := cmp.Or(r.j.Assets[a.ID].Cloud, a.ID)
			go func(n int) { results <- r.fetchAsset(ctx, a, key, have, n) }(serial)
		}
		if running == 0 {
			break
		}
		got := <-results
		running--
		if got.err == nil {
			got.err = r.keep(got, of[got.asset.ID])
		}
		if errors.Is(got.err, syscall.ENOSPC) {
			got.err = ErrNoSpace
		}
		for _, temp := range got.temp { // what keep has not moved
			os.Remove(temp)
		}
		state := r.j.Assets[got.asset.ID]
		switch {
		case got.err == nil:
			cloudFails = 0
			state.Modified, state.Problem = got.asset.Modified, ""
			for _, f := range got.files {
				bytes += f.Size
				r.report.Fetched += f.Size
			}
		case ctx.Err() != nil:
			left = append(left, got.asset)
		case errors.Is(got.err, ErrNoSpace), errors.Is(got.err, ErrStopped), errors.Is(got.err, ErrRefused), errors.As(got.err, new(*os.PathError)), errors.As(got.err, new(*os.LinkError)):
			left = append(left, got.asset)
			stopped = cmp.Or(stopped, got.err)
		case errors.Is(got.err, ErrNoCloud):
			left = append(left, got.asset)
			if cloudFails++; cloudFails >= mostCloudFails || next == len(todo) && running == 0 {
				stopped = cmp.Or(stopped, got.err)
			}
		default:
			cloudFails = 0
			state.Problem = got.err.Error()
		}
		r.tell("Fetching photos from iCloud")
		if r.Now().Sub(saved) > saveEvery {
			if err := r.save(); err != nil {
				stopped = cmp.Or(stopped, err)
			}
			saved = r.Now()
		}
	}
	return append(left, todo[next:]...), stopped
}

// room returns ErrNoSpace if less than need is free.
func (r *run) room(ctx context.Context, need int64) error {
	space, err := r.source.Space(ctx)
	if err != nil {
		return err
	}
	r.report.Space = space
	if space.Free < need {
		return ErrNoSpace
	}
	return nil
}

// fetchAsset fetches what is not in have to the work folder. It changes nothing else.
func (r *run) fetchAsset(ctx context.Context, a Asset, key string, have map[string]*file, serial int) (got fetchedAsset) {
	got = fetchedAsset{asset: a, files: map[string]*file{}, temp: map[string]string{}}
	resources, err := r.source.Resources(ctx, a.ID)
	if err == nil && len(resources) == 0 {
		err = errors.New("Photos has no file for it")
	}
	if err != nil {
		got.err = err
		return got
	}
	got.all = fileNames(key, a.Created, resources)
	for i, res := range resources {
		name := got.all[i]
		if old := have[name]; old != nil && old.Type == res.Type && old.Name == res.Name && isOriginal(res.Type) {
			continue
		}
		temp := r.work(fmt.Sprintf("fetched-%d-%d", serial, i))
		got.temp[name] = temp
		// Some room below the limit is for what was begun just before it was reached.
		f, err := r.source.Fetch(ctx, a.ID, res, temp, r.KeepFree/2)
		if err != nil {
			got.err = err
			return got
		}
		info, err := os.Stat(temp)
		if err != nil {
			got.err = err
			return got
		}
		if info.Size() != f.Size {
			got.err = fmt.Errorf("%d bytes of %s were written, and not %d", info.Size(), res.Name, f.Size)
			return got
		}
		got.files[name] = &file{Asset: a.ID, Type: res.Type, Name: res.Name, Size: f.Size, SHA256: f.SHA256, Time: timeOf(a.Created), Created: a.Created}
	}
	return got
}

// keep moves what was fetched to the library folder, and removes the files that the asset no
// longer has, such as those of an edit that was undone. had are the files from before.
func (r *run) keep(got fetchedAsset, had []string) error {
	for name, f := range got.files {
		if err := os.Chtimes(got.temp[name], f.Time, f.Time); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(r.local(name)), 0o700); err != nil {
			return err
		}
		if err := os.Rename(got.temp[name], r.local(name)); err != nil {
			return err
		}
		delete(got.temp, name)
		// Not before the file is there. After a crash in between, tidy sees another time.
		r.j.Files[name] = f
	}
	for _, name := range had {
		if !slices.Contains(got.all, name) {
			if err := r.remove(name); err != nil {
				return err
			}
		}
	}
	return nil
}

// backup makes a snapshot of the library folder and then empties the files that it holds.
// whole is false if the snapshot lacked files. It is then removed, and what it lacked is
// fetched again.
func (r *run) backup(ctx context.Context) (whole bool, err error) {
	r.tell(Uploading)
	if err := r.writeIndex(ctx); err != nil {
		return false, err
	}
	// The time and size of a placeholder are those of the file, but the rest is not.
	options := []string{"--ignore-ctime", "--ignore-inode"}
	snapshots, err := r.repo.Snapshots(ctx, r.folder())
	if err != nil {
		return false, err
	}
	// Any snapshot will do: a placeholder that it does not have cannot be read, which
	// shows. But the good one has them all.
	if slices.ContainsFunc(snapshots, func(s restic.Snapshot) bool { return s.ID == r.j.Good }) {
		options = append(options, "--parent="+r.j.Good)
	}
	res, err := r.repo.BackupWith(ctx, r.folder(), nil, options...)
	if err != nil {
		return false, err
	}
	lacks, err := r.lacks(ctx, res)
	if err != nil || len(lacks) > 0 {
		r.j.Bad = append(r.j.Bad, res.SnapshotID)
		if err := errors.Join(err, r.save()); err != nil {
			return false, err
		}
		log.Printf("photos: the snapshot %s lacks %d files, such as %s, so it is removed, and they are fetched again", res.SnapshotID, len(lacks), lacks[0])
		for _, name := range lacks {
			r.j.Incomplete = true
			r.j.forget(name)
			if err := r.remove(name); err != nil {
				return false, err
			}
		}
		if err := r.save(); err != nil {
			return false, err
		}
		return false, r.removeBad(ctx)
	}

	var full []string
	for name, f := range r.j.Files {
		if !f.Saved {
			f.Saved = true
			full = append(full, name)
		}
	}
	r.j.Good = res.SnapshotID
	if err := r.save(); err != nil {
		return false, err
	}
	if err := r.empty(full); err != nil {
		return false, err
	}
	r.result.SnapshotID = res.SnapshotID
	r.result.FilesNew += res.FilesNew
	r.result.FilesChanged += res.FilesChanged
	r.result.BytesAdded += res.BytesAdded
	if len(full) > 0 && r.room(ctx, 0) == nil {
		log.Printf("photos: %d files are backed up and emptied. %s is free on this computer, or %s with what macOS says it can remove by itself", len(full), size(r.report.Space.Free), size(r.report.Space.Usable))
	}
	return true, nil
}

// lacks returns the files that should be in a new snapshot, but are not, or not as they are
// in the journal. An error means that this is not known, so the snapshot cannot be used.
func (r *run) lacks(ctx context.Context, res restic.BackupResult) ([]string, error) {
	nodes, err := r.repo.List(ctx, res.SnapshotID)
	if err != nil {
		return nil, err
	}
	stored, err := restic.Resolve(r.folder())
	if err != nil {
		return nil, err
	}
	in := map[string]restic.Node{}
	for _, n := range nodes {
		if local := restic.LocalPath(stored, n.Path); local != "" && n.Type == "file" {
			rel, err := filepath.Rel(stored, local)
			if err != nil {
				return nil, err
			}
			in[filepath.ToSlash(rel)] = n
		}
	}
	var lacks []string
	for name, f := range r.j.Files {
		if n, ok := in[name]; !ok || n.Size != f.Size || !n.ModTime.Equal(f.Time) {
			lacks = append(lacks, name)
		}
	}
	slices.Sort(lacks)
	if len(lacks) == 0 && len(res.Unreadable) > 0 {
		first := res.Unreadable[0]
		return nil, fmt.Errorf("restic could not read %s: %s", first.Path, first.Message)
	}
	return lacks, nil
}

// index is the file in the backup that tells what Photos knows, and a file does not.
type index struct {
	About  string
	Files  map[string]indexFile // by path
	Albums []indexAlbum
}

type indexFile struct {
	Name     string // the original one
	Type     string
	Created  time.Time
	Favorite bool `json:",omitempty"`
	SHA256   string
}

type indexAlbum struct {
	Title string
	Files []string
}

func (r *run) writeIndex(ctx context.Context) error {
	albums, err := r.source.Albums(ctx)
	if err != nil {
		log.Printf("photos: the albums could not be read, so the backup has them as they were: %v", err)
		if _, err := os.Stat(r.local(indexName)); err == nil {
			return nil
		}
	}
	favorite := map[string]bool{}
	for _, a := range r.listed {
		favorite[a.ID] = a.Favorite
	}
	x := index{About: "The photos in this folder, and the albums they were in. Written by Rootcellar.", Files: map[string]indexFile{}}
	for name, f := range r.j.Files {
		x.Files[name] = indexFile{f.Name, f.Type, f.Created.UTC(), favorite[f.Asset], f.SHA256}
	}
	files := r.j.filesOf()
	for _, a := range albums {
		in := indexAlbum{Title: a.Title}
		for _, id := range a.Assets {
			in.Files = append(in.Files, slices.Sorted(slices.Values(files[id]))...)
		}
		x.Albums = append(x.Albums, in)
	}
	b, err := json.MarshalIndent(x, "", " ")
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(r.local(indexName)); err == nil && bytes.Equal(old, b) {
		return nil
	}
	// Not with a temporary file in the folder that is backed up.
	temp := r.work(indexName)
	if err := atomicfile.Write(temp, b, nil); err != nil {
		return err
	}
	return os.Rename(temp, r.local(indexName))
}

// count brings the numbers in the report up to date.
func (r *run) count() {
	files := r.j.filesOf()
	r.report.Total, r.report.Saved, r.report.Failed, r.report.Gone, r.report.Bytes = len(r.listed), 0, 0, 0, 0
	r.report.WhyFailed = nil
	for _, a := range r.listed {
		s := r.j.Assets[a.ID]
		if s.Problem != "" {
			r.report.Failed++
			if len(r.report.WhyFailed) < reasonsTold {
				r.report.WhyFailed = append(r.report.WhyFailed, a.from()+": "+s.Problem)
			}
		}
		names := files[a.ID]
		if !s.Modified.IsZero() && len(names) > 0 && !slices.ContainsFunc(names, func(name string) bool { return !r.j.Files[name].Saved }) {
			r.report.Saved++
		}
	}
	for _, a := range r.j.Assets {
		if !a.Gone.IsZero() {
			r.report.Gone++
		}
	}
	for f := range maps.Values(r.j.Files) {
		if f.Saved {
			r.report.Bytes += f.Size
		}
	}
}

// KeepSnapshots tells whether no snapshot of the photos may be removed, as the newest one
// may lack photos that an older one has.
func (l *Library) KeepSnapshots(ctx context.Context, repo Repo) (bool, error) {
	j, fresh, err := loadJournal(l.journalPath())
	if err != nil || fresh || j.Incomplete || len(j.Bad) > 0 {
		return true, nil // the next backup makes a new journal, or removes the bad ones
	}
	snapshots, err := repo.Snapshots(ctx, Folder(l.Dir))
	if err != nil || len(snapshots) == 0 {
		return true, err
	}
	return snapshots[len(snapshots)-1].ID != j.Good, nil
}

// Checksum returns the SHA-256 in hexadecimal that a file had when it was fetched, given its
// path from restic.Repo.List in the newest good snapshot. It is "" if that is not known.
func (l *Library) Checksum(snapshotID, item string) string {
	j, _, err := loadJournal(l.journalPath())
	if err != nil || j.Good != snapshotID {
		return ""
	}
	stored, err := restic.Resolve(Folder(l.Dir))
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(stored, restic.LocalPath(stored, item))
	if err != nil {
		return ""
	}
	if f := j.Files[filepath.ToSlash(rel)]; f != nil {
		return strings.ToLower(f.SHA256)
	}
	return ""
}

// Sum returns the SHA-256 of a file in hexadecimal.
func Sum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
