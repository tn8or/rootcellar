// SPDX-License-Identifier: MPL-2.0

// Package cloud backs up the files of a folder that are only in the cloud, without room for
// them all on this computer.
//
// It lets restic back up the folder first, without having any file fetched. What restic could
// not read for that reason is what is missing. A portion of those is fetched, the folder is
// backed up again, and the space of what is now in the backup is freed. restic takes a file
// whose space was freed over from the backup before, as its size and time are the same. So
// every snapshot has every file that was fetched so far.
package cloud

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/restic"
)

// Repo is what is needed from restic.Repo, which must have CloudFiles and InPortions set.
type Repo interface {
	BackupWith(ctx context.Context, folder string, excludes []string, options ...string) (restic.BackupResult, error)
}

// Service is the system's access to files in the cloud. Its methods may be called at the
// same time.
type Service interface {
	// Free is how many bytes are free on the disk, without what the system could remove.
	Free(ctx context.Context) (int64, error)
	// Download has the file or the list of a folder fetched. It gives up with ErrNoSpace
	// when less than floor bytes are free.
	Download(ctx context.Context, path string, size, floor int64) error
	// Evict frees the space of a file. It stays in the cloud.
	Evict(ctx context.Context, path string) error
	Close() error
}

// What a Service can fail with. Any other error is about the one file.
var (
	// ErrBusy is when the service, or the connection to it, does not work now.
	ErrBusy    = errors.New("the service does not answer")
	ErrNoSpace = errors.New("there is too little free space on this computer")
	ErrStopped = errors.New("the program that fetches files from the cloud has stopped")
)

// Fetcher backs up folders with files that are only in the cloud.
type Fetcher struct {
	Dir      string // holds everything that this package writes
	KeepFree int64  // nothing is fetched that would leave less than this free
	// Turn is how long a Backup fetches before it ends, so that other folders get their
	// turn too. BackupResult.More then tells that it can go on at once. Zero is no limit.
	Turn time.Duration
	Open func(ctx context.Context, folder string) (Service, error)
	Now  func() time.Time
	// Sleep waits until the time has passed or ctx ends. Nil is for a real wait.
	Sleep func(ctx context.Context, d time.Duration)
}

var portion int64 = 10e9 // bytes to fetch between two backups; less in tests

const (
	portionFiles = 5000
	fetchers     = 4  // files that are fetched at the same time
	freers       = 16 // files whose space is freed at the same time; iCloud takes 0.65 s for each
	mostTries    = 2  // how often a file is fetched in one Backup
	mostFails    = 3  // how often a file may fail in one Backup
	// sameTime is how much the time of a file may differ. macOS moves it by less than a
	// microsecond the first time that a file is fetched.
	sameTime = time.Millisecond
)

// What files that are not fetched have as the reason.
const (
	reasonSpace = "only in the cloud, and there is too little free space on this computer to fetch it"
	reasonCloud = "only in the cloud, and cannot be fetched now"
	reasonGone  = "only in the cloud, and not tried now, as too many others there could not be fetched"
	reasonLost  = "only in the cloud, and its space was freed before it was backed up"
)

// run is one call of Backup.
type run struct {
	*Fetcher
	service Service
	folder  string
	started time.Time
	j       journal
	report  Report
	tries   map[string]int // how often a file was fetched
	fails   map[string]int // how often it could not be
	sources map[string]*source
	reasons map[string]string // why a file is not fetched in this run, by path
}

// Backup backs up folder until nothing in it is missing, or something is in the way. Files
// that could not be fetched are in Unreadable, but not those whose turn comes when More is
// set.
func (f *Fetcher) Backup(ctx context.Context, repo Repo, folder string, excludes []string) (result restic.BackupResult, err error) {
	service, err := f.Open(ctx, folder)
	if err != nil {
		return result, err
	}
	defer service.Close()
	resolved, err := restic.Resolve(folder)
	if err != nil {
		resolved = folder // restic says what is wrong
	}
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return result, err
	}
	r := &run{Fetcher: f, service: service, folder: resolved, started: f.Now(), tries: map[string]int{}, fails: map[string]int{}, sources: map[string]*source{}, reasons: map[string]string{}}
	if r.j, err = loadJournal(r.journalPath()); err != nil {
		return result, err
	}
	r.report = Report{Started: r.started, KeepFree: f.KeepFree, Doing: Uploading}
	r.tell(reportPath(f.Dir, folder))
	defer func() {
		r.report.Doing = ""
		r.report.Ended = true
		r.tell(reportPath(f.Dir, folder))
	}()

	for {
		res, err := repo.BackupWith(ctx, folder, excludes)
		if ctx.Err() != nil {
			return restic.BackupResult{}, ctx.Err()
		}
		waiting, other := split(res.Unreadable)
		nothing := err != nil // a folder with only such files gives no snapshot
		if nothing {
			if restic.KindOf(err) != restic.SourceUnreadable || len(other) > 0 || len(waiting) == 0 && !restic.OnlyInCloud(err.Error()) {
				return res, err
			}
			if len(waiting) == 0 {
				waiting = []string{resolved} // not even the names in it are here
			}
		} else {
			res.FilesNew += result.FilesNew
			res.FilesChanged += result.FilesChanged
			res.BytesAdded += result.BytesAdded
			result = res
			if err := r.free(ctx, waiting, other, func() { r.tell(reportPath(f.Dir, folder)) }); err != nil {
				return result, err
			}
		}
		r.count(waiting)
		left := r.left(waiting)
		over := r.over()
		fetched := 0
		if len(left) > 0 && !over {
			tell := func() { r.tell(reportPath(f.Dir, folder)) }
			r.report.Doing = Fetching
			tell()
			for len(left) > 0 {
				gone := r.gone()
				fetched, err = r.fetch(ctx, left, tell)
				if err := errors.Join(err, ctx.Err()); err != nil {
					return result, err
				}
				if fetched > 0 || r.gone() == gone || r.over() {
					break
				}
				left = r.left(waiting) // a service was given up, and the others get their try
			}
			over = r.over()
			r.report.Doing = Uploading
			tell()
		}
		if fetched > 0 {
			continue
		}
		if nothing {
			for _, path := range waiting {
				result.Unreadable = append(result.Unreadable, restic.FileError{Path: path, Message: r.reason(path)})
			}
			return result, &restic.Error{Kind: restic.SourceUnreadable, ExitCode: -1,
				Message: fmt.Sprintf("nothing in %s was saved: all its files are %s", folder, r.reason(waiting[0]))}
		}
		result.Unreadable = other
		result.More = over && len(left) > 0
		for _, path := range waiting {
			if r.reasons[path] != "" || !result.More {
				result.Unreadable = append(result.Unreadable, restic.FileError{Path: path, Message: r.reason(path)})
			}
		}
		return result, nil
	}
}

// over tells whether others should get their turn.
func (r *run) over() bool { return r.Turn > 0 && r.Now().Sub(r.started) >= r.Turn }

func (r *run) reason(path string) string { return cmp.Or(r.reasons[path], reasonCloud) }

// split returns the files that are only in the cloud, and what else could not be read.
func split(unreadable []restic.FileError) (waiting []string, other []restic.FileError) {
	for _, f := range unreadable {
		if restic.OnlyInCloud(f.Message) {
			waiting = append(waiting, f.Path)
		} else {
			other = append(other, f)
		}
	}
	return waiting, other
}

// left returns those that may be tried now. What had no room is tried again, as the space of
// what was fetched is free now.
func (r *run) left(waiting []string) (left []string) {
	for _, path := range waiting {
		if r.tries[path] >= mostTries {
			r.reasons[path] = cmp.Or(r.reasons[path], reasonLost)
		}
		if why := r.reasons[path]; why == "" || why == reasonSpace {
			delete(r.reasons, path)
			left = append(left, path)
		}
	}
	return left
}

func (r *run) count(waiting []string) {
	r.report.Waiting, r.report.Bytes = len(waiting), 0
	for _, path := range waiting {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			r.report.Bytes += info.Size()
		}
	}
	r.report.Waits = ""
	if r.gone() > 0 {
		r.report.Waits = "cloud"
	}
}

// fetch fetches a portion of the files, and returns how many it got. An error is about all
// of them.
func (r *run) fetch(ctx context.Context, files []string, tell func()) (got int, err error) {
	free, err := r.service.Free(ctx)
	if err != nil {
		return 0, err
	}
	r.report.Free = free
	type item struct {
		path string
		size int64
	}
	var chosen []item
	var bytes int64
	for _, path := range files {
		if bytes >= portion || len(chosen) >= portionFiles {
			break
		}
		info, err := os.Lstat(path)
		if err != nil {
			r.reasons[path] = reasonCloud + ": " + err.Error()
			continue
		}
		size := int64(0)
		if info.Mode().IsRegular() {
			size = info.Size()
		}
		if free-bytes-size < r.KeepFree {
			r.reasons[path], r.report.Waits = reasonSpace, "space"
			continue
		}
		if info.Mode().IsRegular() {
			r.j[path] = file{size, info.ModTime()}
		}
		bytes += size
		chosen = append(chosen, item{path, size})
	}
	// Before they are fetched, so that the space is freed also after a crash.
	if err := r.j.save(r.journalPath()); err != nil {
		return 0, err
	}

	queues := map[*source][]item{}
	var sources []*source
	for _, it := range chosen {
		of := r.source(it.path)
		if queues[of] == nil {
			sources = append(sources, of)
		}
		queues[of] = append(queues[of], it)
	}

	type outcome struct {
		item
		of  *source
		err error
	}
	// What a stopped fetch still does must not hold this up.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan outcome, fetchers)
	running := 0
	var stopped error
	for {
		var wait time.Duration // until a service that has a pause is tried again
		for again := true; again; {
			again = false
			wait = 0
			for _, of := range sources {
				if stopped != nil || ctx.Err() != nil || running == fetchers || len(queues[of]) == 0 || of.gone != nil || r.over() {
					continue
				}
				if left := of.until.Sub(r.Now()); left > 0 {
					if wait == 0 || left < wait {
						wait = left
					}
					continue
				}
				if of.running >= of.limit {
					continue
				}
				it := queues[of][0]
				queues[of] = queues[of][1:]
				running++
				of.running++
				again = true
				// Some room below the limit is for what was begun just before it was reached.
				go func() { results <- outcome{it, of, r.service.Download(ctx, it.path, it.size, r.KeepFree/2)} }()
			}
		}
		if running == 0 {
			if wait == 0 || got > 0 { // what there is can be backed up in the pause
				break
			}
			r.report.Doing = Pausing
			tell()
			r.sleep(ctx, wait)
			r.report.Doing = Fetching
			continue
		}
		o := <-results
		running--
		o.of.running--
		switch {
		case o.err == nil:
			o.of.worked()
			r.tries[o.path]++
			got++
			r.report.Fetched += o.size
		case ctx.Err() != nil:
		case errors.Is(o.err, ErrNoSpace):
			r.reasons[o.path], r.report.Waits = reasonSpace, "space"
			stopped = o.err
		case errors.Is(o.err, ErrStopped):
			stopped = o.err
			err = o.err
		default:
			log.Printf("a file that is only in the cloud was not fetched: %v", o.err)
			if r.fails[o.path]++; r.fails[o.path] >= mostFails {
				r.reasons[o.path] = reasonCloud + ": " + o.err.Error()
			} else {
				queues[o.of] = append(queues[o.of], o.item)
			}
			o.of.failed(o.err, r.Now())
		}
		tell()
	}
	for _, path := range files {
		if gone := r.source(path).gone; gone != nil {
			r.reasons[path] = cmp.Or(r.reasons[path], reasonGone+": "+gone.Error())
		}
	}
	if r.gone() > 0 {
		r.report.Waits = cmp.Or(r.report.Waits, "cloud")
	}
	if got > 0 { // which are backed up first
		err = nil
	}
	return got, err
}

// free frees the space of the files that this package had fetched and that are in the newest
// backup. One that was changed since is left alone. One that is not in the backup for another
// reason keeps its space until it is.
func (r *run) free(ctx context.Context, waiting []string, other []restic.FileError, tell func()) error {
	lacks, unread := map[string]bool{}, map[string]bool{}
	for _, path := range waiting {
		lacks[path] = true
	}
	for _, f := range other {
		unread[f.Path] = true
	}
	var todo []string
	for path, f := range r.j {
		if path != r.folder && !strings.HasPrefix(path, strings.TrimSuffix(r.folder, string(filepath.Separator))+string(filepath.Separator)) {
			continue
		}
		info, err := os.Lstat(path)
		if lacks[path] && r.fails[path] > 0 {
			continue // it may still arrive
		}
		if lacks[path] || err != nil && errors.Is(err, fs.ErrNotExist) || err == nil && !f.is(info) {
			delete(r.j, path)
			continue
		}
		if within(path, unread) {
			continue
		}
		todo = append(todo, path)
	}
	if len(todo) == 0 {
		return r.j.save(r.journalPath())
	}
	r.report.Doing = Freeing
	tell()
	defer func() { r.report.Doing = Uploading }()

	kept := 0
	var why error
	stopped := false // the next backup does the rest
	var mu sync.Mutex
	var all sync.WaitGroup
	next := make(chan string)
	for range min(freers, len(todo)) {
		all.Go(func() {
			for path := range next {
				err := r.service.Evict(ctx, path)
				mu.Lock()
				switch {
				case err == nil:
					delete(r.j, path)
				case ctx.Err() != nil || errors.Is(err, ErrStopped):
					stopped = true
				default:
					kept++
					why = err
				}
				mu.Unlock()
			}
		})
	}
	for _, path := range todo {
		mu.Lock()
		stop := stopped || ctx.Err() != nil
		mu.Unlock()
		if stop {
			break
		}
		next <- path
	}
	close(next)
	all.Wait()
	if kept > 0 {
		log.Printf("the space of %d files that are in the cloud could not be freed, and is tried again after the next backup: %v", kept, why)
	}
	return r.j.save(r.journalPath())
}

// within tells whether path, or a folder that it is in, is one of paths.
func within(path string, paths map[string]bool) bool {
	for len(paths) > 0 {
		if paths[path] {
			return true
		}
		up := filepath.Dir(path)
		if up == path {
			break
		}
		path = up
	}
	return false
}

// journal has the files that were fetched and still take space, by path.
type journal map[string]file

type file struct {
	Size int64
	Time time.Time
}

// is tells whether the file is still as it was.
func (f file) is(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && info.Size() == f.Size && info.ModTime().Sub(f.Time).Abs() < sameTime
}

func (f *Fetcher) journalPath() string { return filepath.Join(f.Dir, "fetched.json") }

func loadJournal(path string) (journal, error) {
	j := journal{}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return j, nil
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &j); err != nil {
		// Only the space of what it had is not freed.
		log.Printf("the list of files that were fetched from the cloud cannot be read: %v", err)
		return journal{}, nil
	}
	return j, nil
}

func (j journal) save(path string) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return atomicfile.Write(path, b, nil)
}
