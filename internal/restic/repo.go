// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ignoreCase is set where the usual file systems ignore letter case in names:
// NTFS, and APFS as macOS sets it up.
const ignoreCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// KnowsCloudFiles is set where restic can tell which files are only in the cloud, as
// OneDrive and iCloud can keep them. To read one, the system has to fetch it, and there
// may be more of them than the disk has room for.
const KnowsCloudFiles = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// Repo is one machine's use of a repository.
type Repo struct {
	R       *Runner
	Machine string // a fixed ID, passed as --host, so that a new host name changes nothing

	// OnProgress, if set, is called several times a second while Backup runs, with the
	// folder that Backup was given. It is called on the goroutine that called Backup.
	OnProgress func(folder string, p Progress)

	// OnRestore is as OnProgress, while Restore runs.
	OnRestore func(RestoreProgress)

	// CloudFiles makes Backup also read files that are only in the cloud.
	CloudFiles bool

	// InPortions makes Backup not have any file fetched, although CloudFiles is set. Those
	// that it cannot take over from the backup before are in Unreadable, see OnlyInCloud.
	InPortions bool

	// Snapshot makes Backup read from a shadow copy, which also has the files that other
	// programs keep locked. restic refuses it where CanSnapshot is false.
	Snapshot bool
}

func (r *Repo) skipsCloudFiles() bool { return KnowsCloudFiles && !r.CloudFiles }

// Progress is how far a backup is. Files that are already in the repository count as
// done when restic has read them. The totals grow until restic has counted everything.
type Progress struct {
	FilesDone, TotalFiles int
	BytesDone, TotalBytes int64
	SecondsLeft           int64 // 0 if restic does not know yet, or hardly moves
}

// RestoreProgress is how far a restore is. What is done is not verified yet. The total is 0
// until restic has looked at all folders.
type RestoreProgress struct{ BytesDone, TotalBytes int64 }

// FileError is a file or folder that could not be read.
type FileError struct{ Path, Message string }

// BackupResult describes a saved snapshot.
type BackupResult struct {
	SnapshotID             string
	FilesNew, FilesChanged int
	BytesAdded             int64 // to the repository, after compression
	Unreadable             []FileError
	// NoSnapshot is restic's reason if Repo.Snapshot is set, but no shadow copy was made.
	// Files that were locked are then in Unreadable.
	NoSnapshot string
	Shadowed   bool // whether it read from a shadow copy
	// More tells that the backup is good, but ended early to let others in, and can go on.
	// Only what is fetched from the cloud does.
	More bool
}

// Snapshot is a saved snapshot.
type Snapshot struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Paths []string  `json:"paths"`
	// Machine is the ID of the computer that made it, from Repo.Machine there.
	Machine string `json:"hostname"`
	// Summary is about the backup that made it; nil if that was not saved.
	Summary *struct {
		Files int       `json:"total_files_processed"`
		End   time.Time `json:"backup_end"`
	} `json:"summary"`
}

// Key is a password that opens the repository.
type Key struct {
	ID      string `json:"id"`
	User    string `json:"userName"`
	Current bool   `json:"current"` // the one in use
}

// Node is a file or folder in a snapshot. Path uses slashes on every system;
// C:\Users is /C/Users.
type Node struct {
	Path    string    `json:"path"`
	Type    string    `json:"type"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mtime"`
	// ChangeTime also changes with the file's metadata, and programs cannot set it.
	ChangeTime time.Time `json:"ctime"`
}

// message is a JSON line from restic. Only the fields of its Type are set.
type message struct {
	Type string `json:"message_type"`

	// error
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
	Text   string `json:"message"` // check puts it here instead of in Error
	During string `json:"during"`
	Item   string `json:"item"`

	// summary of a backup
	SnapshotID     string `json:"snapshot_id"`
	FilesProcessed int    `json:"total_files_processed"` // new, changed and unchanged
	FilesNew       int    `json:"files_new"`
	FilesChanged   int    `json:"files_changed"`
	BytesAdded     int64  `json:"data_added_packed"`

	// summary of a restore, and status of a backup
	TotalFiles int `json:"total_files"`

	// status and summary of a restore
	BytesRestored int64 `json:"bytes_restored"`

	// status of a backup
	FilesDone   int   `json:"files_done"`
	BytesDone   int64 `json:"bytes_done"`
	TotalBytes  int64 `json:"total_bytes"` // also of a restore
	SecondsLeft int64 `json:"seconds_remaining"`
}

// Init creates the repository.
func (r *Repo) Init(ctx context.Context) error {
	err := r.R.Run(ctx, nil, "init", "--json")
	var e *Error
	if errors.As(err, &e) {
		// restic writes the first key before the config, and only the config
		// makes it a repository.
		first, _, _ := strings.Cut(e.Message, "\n")
		if reason(first) == "repository already contains keys" {
			return fmt.Errorf("an earlier setup was interrupted and left a part of a repository at the target. If the folder has never held backups, empty it and try again; otherwise its config file is missing, and nothing must be deleted: %w", err)
		}
	}
	return err
}

// Open checks that the repository exists and that the password opens it.
func (r *Repo) Open(ctx context.Context) error {
	return r.R.Run(ctx, nil, "cat", "--json", "config")
}

// ID returns the ID of the repository, which never changes.
func (r *Repo) ID(ctx context.Context) (string, error) {
	var b []byte
	err := r.R.Run(ctx, func(line []byte) { b = append(b, line...) }, "cat", "--json", "config")
	if err != nil {
		return "", err
	}
	var config struct {
		ID string `json:"id"`
	}
	// stderr may have added lines before it.
	if start := bytes.LastIndexByte(b, '{'); start >= 0 {
		b = b[start:]
	}
	if err := json.Unmarshal(b, &config); err != nil || config.ID == "" {
		return "", errors.New("restic did not tell the ID of the repository")
	}
	return config.ID, nil
}

// Backup saves a snapshot of folder. What could not be read is listed in the
// result and is not an error, unless nothing in the folder was saved. excludes
// are restic patterns; one with a full path must use the path that Resolve
// returns.
func (r *Repo) Backup(ctx context.Context, folder string, excludes []string) (BackupResult, error) {
	return r.BackupWith(ctx, folder, excludes)
}

// BackupWith is Backup with more options for restic.
func (r *Repo) BackupWith(ctx context.Context, folder string, excludes []string, more ...string) (BackupResult, error) {
	if err := r.needMachine(); err != nil {
		return BackupResult{}, err
	}
	undo, err := fetchCloudFiles(r.CloudFiles && !r.InPortions)
	if err != nil {
		log.Print(err) // the files that it is about are then listed as unreadable
	}
	defer undo()
	entries, unread := readFolder(folder)
	if unread != nil {
		return BackupResult{}, unread
	}
	given := folder
	folder, err = Resolve(folder)
	if err != nil {
		return BackupResult{}, notReported(SourceUnreadable, "%v", err)
	}

	var args []string
	if r.skipsCloudFiles() {
		args = append(args, "--exclude-cloud-files")
	}
	if r.InPortions {
		// macOS changes it when it fetches a file or frees its space.
		args = append(args, "--ignore-ctime")
	}
	// Not through a file: restic expands $VAR, trims spaces and skips lines
	// with # there.
	exclude := "--exclude="
	if ignoreCase {
		exclude = "--iexclude="
	}
	for _, pattern := range excludes {
		args = append(args, exclude+pattern)
	}
	args = append(args, "--", folder)

	var res BackupResult
	files := 0
	save := func(options ...string) error {
		res, files = BackupResult{}, 0
		return r.runUnlocked(ctx, func(m message) {
			switch {
			case m.Type == "status" && r.OnProgress != nil:
				r.OnProgress(given, Progress{m.FilesDone, m.TotalFiles, m.BytesDone, m.TotalBytes, m.SecondsLeft})
			case m.Type == "summary":
				res.SnapshotID, res.BytesAdded = m.SnapshotID, m.BytesAdded
				res.FilesNew, res.FilesChanged = m.FilesNew, m.FilesChanged
				files = m.FilesProcessed
			// The same errors also come during "scan".
			case m.Type == "error" && m.During == "archival":
				reason, about := aboutSnapshot(m.Error.Message)
				switch {
				case !about:
					res.Unreadable = append(res.Unreadable, FileError{m.Item, PlainReason(m.Error.Message)})
				case reason == "":
					log.Printf("the shadow copy of the disk may be left: %s", m.Error.Message)
				case res.NoSnapshot == "":
					res.NoSnapshot = reason
				}
			}
		}, slices.Concat([]string{"backup", "--json", "--host=" + r.Machine}, options, more, args)...)
	}
	if r.Snapshot {
		err = save("--use-fs-snapshot")
		if reason := refusesSnapshot(err); reason != "" {
			err = save()
			res.NoSnapshot = reason
		}
		res.Shadowed = res.NoSnapshot == ""
	} else {
		err = save()
	}

	var e *Error
	if errors.As(err, &e) && (e.ExitCode != 3 || e.Kind == Interrupted) {
		return BackupResult{}, err
	}
	if res.SnapshotID == "" {
		return BackupResult{}, notReported(Unknown, "backup reported no snapshot")
	}
	if files > 0 || len(entries) == 0 {
		return res, nil
	}

	// Without files, the snapshot may still hold folders.
	nodes, err := r.List(ctx, res.SnapshotID)
	if err != nil {
		return BackupResult{}, fmt.Errorf("the new snapshot %s may be empty, but could not be listed: %w", res.SnapshotID, err)
	}
	stored := snapshotPath(folder)
	if slices.ContainsFunc(nodes, func(n Node) bool { return strings.Count(n.Path, "/") > len(stored) }) {
		return res, nil
	}
	cause := r.whyEmpty(folder, res.Unreadable)
	if cause == nil {
		return res, nil
	}
	// A listing without the folder or one above it may not be the whole truth.
	if !slices.ContainsFunc(nodes, func(n Node) bool { return leadsTo(n.Path, stored) }) {
		cause.Message += fmt.Sprintf("; the snapshot %s was kept, as it does not show the folder", res.SnapshotID)
	} else if err := r.RemoveSnapshot(ctx, res.SnapshotID); err != nil {
		cause.Message += fmt.Sprintf("; the empty snapshot %s could not be removed: %v", res.SnapshotID, err)
	}
	return BackupResult{Unreadable: res.Unreadable}, cause
}

// What restic reports as an error for a file, but is about a shadow copy. After the first,
// it goes on without one. The second is about a disk that is mounted in a folder, whose
// files are then read as they are. The third comes when all is saved, and does no harm, as
// Windows removes the shadow copy when restic has ended.
var (
	noSnapshot      = regexp.MustCompile(`^failed to create snapshot for \[[^\]]*\]: `)
	noMountSnapshot = regexp.MustCompile(`^VSS error: GetSnapshotProperties\(\) for mount point `)
	snapshotIsLeft  = regexp.MustCompile(`^failed to delete VSS snapshot: `)
)

// aboutSnapshot tells whether an error for a file is about a shadow copy instead. reason is
// why there is none, or "" if there was one.
func aboutSnapshot(message string) (reason string, about bool) {
	if at := noSnapshot.FindStringIndex(message); at != nil {
		return message[at[1]:], true
	}
	if noMountSnapshot.MatchString(message) {
		return message, true
	}
	return "", snapshotIsLeft.MatchString(message)
}

// refusesSnapshot returns the reason if err means that restic did not begin, as it looks
// first whether it may use shadow copies at all, and "" otherwise.
func refusesSnapshot(err error) string {
	var e *Error
	if !errors.As(err, &e) || e.ExitCode != 1 || e.Kind == Interrupted {
		return ""
	}
	first, _, _ := strings.Cut(e.Message, "\n")
	if strings.HasPrefix(first, "VSS error: ") || strings.HasPrefix(first, "Failed to ") && strings.Contains(first, "VssApi.dll") {
		return first
	}
	return ""
}

// readFolder returns what is in folder.
func readFolder(folder string) ([]os.DirEntry, *Error) {
	entries, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, notReported(SourceMissing, "%v", err)
	} else if err != nil {
		return nil, notReported(SourceUnreadable, "%s", PlainReason(err.Error()))
	}
	return entries, nil
}

const notFetched = "only in the cloud, and not fetched to this computer"

// OnlyInCloud tells whether message, from a FileError or an Error, is about a file that is
// only in the cloud and was not to be fetched.
func OnlyInCloud(message string) bool { return strings.HasSuffix(message, notFetched) }

// PlainReason returns why a file cannot be read, in words for a person. macOS says
// "resource deadlock avoided" about a file that is only in the cloud when a program may not
// have it fetched.
func PlainReason(message string) string {
	if before, ok := strings.CutSuffix(message, "resource deadlock avoided"); ok {
		return before + notFetched
	}
	return message
}

// whyEmpty says why nothing in folder was saved, or returns nil if the folder
// has become empty.
func (r *Repo) whyEmpty(folder string, unreadable []FileError) *Error {
	entries, err := readFolder(folder)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	if len(unreadable) == 0 {
		cloud := ""
		if r.skipsCloudFiles() {
			cloud = ", or all its files are only in the cloud"
		}
		return notReported(SourceExcluded, "nothing in %s was saved: an exclude rule leaves out everything in the folder, or matches the folder or one above it%s", folder, cloud)
	}
	first := unreadable[0]
	if i := slices.IndexFunc(unreadable, func(f FileError) bool { return samePath(f.Path, folder) }); i >= 0 {
		first = unreadable[i]
	}
	return notReported(SourceUnreadable, "nothing in %s was saved: %s", folder, first.Message)
}

// snapshotPath returns the elements of the path that folder has in a snapshot.
// The volume on Windows is one element.
func snapshotPath(folder string) []string {
	var elements []string
	volume := filepath.VolumeName(folder)
	if volume != "" {
		elements = append(elements, strings.TrimSuffix(volume, ":"))
	}
	if rest := strings.Trim(filepath.ToSlash(folder[len(volume):]), "/"); rest != "" {
		elements = append(elements, strings.Split(rest, "/")...)
	}
	return elements
}

// ItemPath returns the path that List gives the file or folder at the absolute
// path local on this machine.
func ItemPath(local string) string {
	return "/" + strings.Join(snapshotPath(local), "/")
}

// leadsTo tells whether the path of a node is that of folder, from snapshotPath,
// or of a folder above it.
func leadsTo(node string, folder []string) bool {
	elements := strings.Split(strings.Trim(node, "/"), "/")
	return len(elements) <= len(folder) && slices.EqualFunc(elements, folder[:len(elements)], sameName)
}

// LocalPath returns where the item with the given path from List was on this
// machine, given the folder from Snapshot.Paths. It returns "" if the item is not
// inside the folder.
func LocalPath(folder, item string) string {
	stored := snapshotPath(folder)
	elements := strings.Split(strings.Trim(item, "/"), "/")
	if len(elements) <= len(stored) || !slices.EqualFunc(stored, elements[:len(stored)], sameName) {
		return ""
	}
	return filepath.Join(folder, filepath.Join(elements[len(stored):]...))
}

// RemoveSnapshot removes one snapshot, given its full ID.
func (r *Repo) RemoveSnapshot(ctx context.Context, id string) error {
	if len(id) != 64 {
		return fmt.Errorf("%q is not a full snapshot ID", id)
	}
	if err := r.runUnlocked(ctx, nil, "forget", "--json", "--", id); err != nil {
		return err
	}
	// restic also succeeds if it did not find or could not remove the snapshot.
	left, err := r.Snapshots(ctx, "")
	if err != nil {
		return err
	}
	if slices.ContainsFunc(left, func(s Snapshot) bool { return s.ID == id }) {
		return errors.New("it is still there")
	}
	return nil
}

// RemoveSnapshots removes snapshots of any machine, given their full IDs, and returns how many
// of them are left, or -1 if that is not known. restic wants the repository for itself, so the error is Locked while a backup
// runs. The space is freed by the next Prune.
func (r *Repo) RemoveSnapshots(ctx context.Context, ids []string) (left int, err error) {
	for _, id := range ids {
		if len(id) != 64 {
			return len(ids), fmt.Errorf("%q is not a full snapshot ID", id)
		}
	}
	const most = 200 // for each restic, as Windows takes no longer command
	for some := range slices.Chunk(ids, most) {
		if err = r.runUnlocked(ctx, nil, append([]string{"forget", "--json", "--"}, some...)...); err != nil {
			break
		}
	}
	// restic also succeeds if it did not find or could not remove one.
	all, listErr := r.AllSnapshots(ctx)
	if listErr != nil {
		return -1, cmp.Or(err, listErr)
	}
	for _, s := range all {
		if slices.Contains(ids, s.ID) {
			left++
		}
	}
	if err == nil && left > 0 {
		err = fmt.Errorf("%d of %d snapshots are still there", left, len(ids))
	}
	return left, err
}

// Snapshots returns this machine's snapshots of folder, or of every folder if it
// is "", oldest first. It is an error if one of the repository's snapshots cannot
// be read, as the list may then lack it.
func (r *Repo) Snapshots(ctx context.Context, folder string) ([]Snapshot, error) {
	if err := r.needMachine(); err != nil {
		return nil, err
	}
	all, err := r.snapshots(ctx, "--host="+r.Machine)
	if err != nil {
		return nil, err
	}
	if folder != "" {
		// A folder that is gone keeps the path it was given.
		stored, err := Resolve(folder)
		if err != nil {
			stored = folder
		}
		all = slices.DeleteFunc(all, func(s Snapshot) bool {
			return !slices.ContainsFunc(s.Paths, func(p string) bool { return samePath(p, stored) })
		})
	}
	return all, nil
}

// AllSnapshots returns every snapshot in the repository, oldest first, also those
// from a machine that this one has replaced. If some cannot be read, it returns the
// others and an error, as those can still be restored.
func (r *Repo) AllSnapshots(ctx context.Context) ([]Snapshot, error) {
	return r.snapshots(ctx)
}

func (r *Repo) snapshots(ctx context.Context, options ...string) ([]Snapshot, error) {
	var all []Snapshot
	stderr, err := r.array(ctx, &all, append([]string{"snapshots", "--json"}, options...)...)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(all, func(a, b Snapshot) int { return a.Time.Compare(b.Time) })
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Ignoring ") || strings.HasPrefix(line, "could not load snapshots: ") {
			// Earlier lines tell why the target could not be read.
			return all, notReported(r.R.classify(1, "", stderr).Kind, "a snapshot could not be read: %s", line)
		}
	}
	return all, nil
}

// Forget removes this machine's old snapshots. For each folder it keeps all from
// the keepAllDays before the newest snapshot, and one a month from at least the
// keepMonthly months before that. Only months with snapshots count, so a long
// pause or a clock that was wrong once does not remove the whole history.
func (r *Repo) Forget(ctx context.Context, keepAllDays, keepMonthly int) error {
	return r.forget(ctx, keepAllDays, keepMonthly)
}

// ForgetExcept is Forget, but keeps every snapshot of one folder.
func (r *Repo) ForgetExcept(ctx context.Context, folder string, keepAllDays, keepMonthly int) error {
	all, err := r.Snapshots(ctx, "")
	if err != nil {
		return err
	}
	stored, err := Resolve(folder)
	if err != nil {
		stored = folder
	}
	var done [][]string
	for _, s := range all {
		kept := slices.ContainsFunc(s.Paths, func(p string) bool { return samePath(p, stored) })
		if kept || slices.ContainsFunc(done, func(paths []string) bool { return slices.Equal(paths, s.Paths) }) {
			continue
		}
		done = append(done, s.Paths)
		var only []string
		for _, p := range s.Paths {
			only = append(only, "--path="+p)
		}
		if err := r.forget(ctx, keepAllDays, keepMonthly, only...); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repo) forget(ctx context.Context, keepAllDays, keepMonthly int, only ...string) error {
	if err := r.needMachine(); err != nil {
		return err
	}
	// restic would go on without the snapshots that it cannot read.
	if _, err := r.Snapshots(ctx, ""); err != nil {
		return err
	}
	// restic also counts the months that keepAllDays touches. With February among
	// them, 90 days can touch 5: three whole ones and a part of one at either end.
	covered := (keepAllDays+29)/30 + 2
	return r.runUnlocked(ctx, nil, append([]string{"forget", "--json", "--host=" + r.Machine, "--group-by=host,paths",
		fmt.Sprintf("--keep-within=%dd", keepAllDays),
		fmt.Sprintf("--keep-monthly=%d", keepMonthly+covered)}, only...)...)
}

// Prune frees the space that no snapshot uses.
func (r *Repo) Prune(ctx context.Context) error {
	return r.runUnlocked(ctx, nil, "prune", "--json")
}

// What "repair index" says about damage: pack files that are gone or have the wrong
// size, and index files that cannot be read.
var (
	goneFromIndex  = regexp.MustCompile(`^removing not found pack file [0-9a-f]{64}`)
	resizedInIndex = regexp.MustCompile(`^reindexing pack file [0-9a-f]{64} with unexpected size `)
	invalidIndex   = regexp.MustCompile(`^removing invalid index [0-9a-f]{64}: `)
)

// Reindex makes restic find what a backup that was cut off has sent. restic only uses
// what is in an index, and saves one about every 10 minutes. It needs the repository for
// itself, so it is Locked while anything else uses it.
//
// The error is Damaged if the index had files that are gone or damaged. They are then out
// of it, so the next backup sends their content again if it can, and calling this again
// gives no error.
func (r *Repo) Reindex(ctx context.Context) error {
	return r.retryLocked(ctx, func() error {
		var damage lines
		wrong := false
		err := r.R.Run(ctx, func(line []byte) {
			text := string(line)
			switch {
			case goneFromIndex.MatchString(text):
			case resizedInIndex.MatchString(text):
				wrong = true
			// An index that only could not be fetched is made again from the pack files.
			case invalidIndex.MatchString(text) && textKind(reason(text)) == Damaged:
				wrong = true
			default:
				return
			}
			damage.add(text, r.R.Password)
		}, "repair", "index", "--json")
		if err != nil || len(damage.kept) == 0 {
			return err
		}
		return &Error{Kind: Damaged, Message: damage.after("the index had files that are gone or damaged"), WrongData: wrong}
	})
}

// These match what check says about one pack file of the repository.
var (
	missingPack = regexp.MustCompile(`^pack [0-9a-f]{64}: does not exist\n?$`)
	cutOffPack  = regexp.MustCompile(`^pack [0-9a-f]{64}: unexpected file size: `)
	wrongPack   = regexp.MustCompile(`^pack [0-9a-f]{64} contains [0-9]+ errors: `)
	// partialPack is a wrongPack that only says that the reading was cut short.
	partialPack = regexp.MustCompile(`^pack [0-9a-f]{64} contains 1 errors: \[partial download error: `)
	// lostItem is a folder, or content of a file, that no pack has.
	lostItem = regexp.MustCompile(`^\s*(tree [0-9a-f]{64}: |id [0-9a-f]{64} not found)`)
	// notDamage is what check says about its attempts, and its advice.
	notDamage = regexp.MustCompile(`^\s*((Load|List|Save)\(|download error|error for tree |The repository contains|restic |Damaged pack files|$)`)
)

// failedLoad is what restic says when it gives a file of the repository up. Its end is the reason.
var failedLoad = regexp.MustCompile(`(?s)^Load\(<[a-z]+/[0-9a-f]*>, [0-9]+, [0-9]+\) failed: (.*)$`)

// concernsStorage tells whether kind is about the way to the storage, and not about what is in it.
func concernsStorage(kind Kind) bool {
	return kind == Offline || kind == KeyRejected || kind == NoBucket
}

// lines keeps the first few lines that it gets, for a message that is not too long.
type lines struct {
	kept []string
	more int
}

func (l *lines) add(text, password string) {
	const most, longest = 5, 300
	if len(l.kept) == most {
		l.more++
		return
	}
	if password != "" { // before it is cut, as that could leave a part
		text = strings.ReplaceAll(text, password, "***")
	}
	if r := []rune(strings.TrimSpace(text)); len(r) > longest {
		text = string(r[:longest]) + "..."
	}
	l.kept = append(l.kept, strings.TrimSpace(text))
}

// after returns message followed by the lines.
func (l *lines) after(message string) string {
	message = strings.Join(append([]string{message}, l.kept...), "\n")
	if l.more > 0 {
		message += fmt.Sprintf("\nand %d more", l.more)
	}
	return message
}

// Check looks for damage. It reads readPercent of the data; with 0 it only
// checks that the files are there and fit together. If there is damage, the error has
// the first few lines about it.
func (r *Repo) Check(ctx context.Context, readPercent int) error {
	args := []string{"check", "--json"}
	if readPercent >= 100 {
		args = append(args, "--read-data")
	} else if readPercent > 0 {
		args = append(args, "--read-data-subset="+strconv.Itoa(readPercent)+"%")
	}
	refused := Unknown // why a storage with buckets did not give us a file
	var dropped, full, missing, listFailed, cutOff, wrong bool
	var gone, bad, unknown lines
	err := r.runUnlocked(ctx, func(m message) {
		switch text := m.Text; {
		case missingPack.MatchString(text):
			gone.add(text, r.R.Password)
		case partialPack.MatchString(text), notDamage.MatchString(text):
		case cutOffPack.MatchString(text), wrongPack.MatchString(text), lostItem.MatchString(text):
			bad.add(text, r.R.Password)
		default:
			unknown.add(text, r.R.Password)
		}
		// Other messages quote file names.
		dropped = dropped || strings.HasPrefix(m.Text, "Load(<") && strings.Contains(m.Text, " failed: ssh command exited")
		if found := failedLoad.FindStringSubmatch(m.Text); found != nil && refused == Unknown {
			refused = cmp.Or(bucketKind(found[1]), textKind(found[1]))
		}
		full = full || strings.HasPrefix(m.Text, "Load(<") && r.R.localFull(m.Text)
		missing = missing || missingPack.MatchString(m.Text)
		listFailed = listFailed || strings.HasPrefix(m.Text, "List(data) failed: ")
		cutOff = cutOff || cutOffPack.MatchString(m.Text)
		wrong = wrong || strings.Contains(quoted.ReplaceAllString(m.Text, ""), wrongText) ||
			wrongPack.MatchString(m.Text) && !partialPack.MatchString(m.Text)
	}, args...)
	// restic also calls files damaged that it could not fetch or put in its cache.
	var e *Error
	if !errors.As(err, &e) || e.Kind != Damaged {
		return err
	}
	e.WrongData = wrong
	if listFailed {
		gone = lines{} // they may be there
	}
	if len(gone.kept)+len(bad.kept) == 0 {
		bad = unknown
	}
	e.Message = bad.after(gone.after(e.Message))
	switch {
	// When the list of packs was cut short, the rest of them seem to be missing.
	case wrong, cutOff, missing && !listFailed:
		return err
	case full:
		return &Error{Kind: LocalDiskFull, ExitCode: e.ExitCode, Message: "no room for restic's cache on this machine's disk"}
	case dropped:
		return &Error{Kind: Offline, ExitCode: e.ExitCode, Message: "the connection was lost during the check"}
	case concernsStorage(refused):
		return &Error{Kind: refused, ExitCode: e.ExitCode, Message: "the storage did not give its files during the check"}
	case listFailed:
		return &Error{Kind: Offline, ExitCode: e.ExitCode, Message: "the target could not list its data files"}
	}
	return err
}

// AddKey adds a password. user is a label that Keys returns.
func (r *Repo) AddKey(ctx context.Context, user, password string) error {
	// restic reads one line and may trim it, so the key would get another password.
	if password == "" || strings.TrimSpace(password) != password || strings.ContainsAny(password, "\r\n") {
		return errors.New("a repository password must be one line and must not be empty or start or end with white space")
	}
	// On stdin, as a file could be left behind.
	_, err := r.R.run(ctx, password+"\n", nil, "key", "add", "--json", "--host="+r.Machine, "--user="+user)
	return err
}

// Keys returns the passwords that open the repository. If some could not be
// read, it returns the others and an error, as the missing ones may still work.
func (r *Repo) Keys(ctx context.Context) ([]Key, error) {
	var keys []Key
	err := r.retryLocked(ctx, func() error {
		keys = nil
		stderr, err := r.array(ctx, &keys, "key", "list", "--json")
		if err != nil {
			return err
		}
		for line := range strings.Lines(stderr) {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "LoadKey() failed") {
				return notReported(textKind(reason(line)), "a key of the repository could not be read: %s", line)
			}
		}
		return nil
	})
	return keys, err
}

// RemoveKey removes a key. restic refuses to remove the one in use.
func (r *Repo) RemoveKey(ctx context.Context, id string) error {
	return r.runUnlocked(ctx, nil, "key", "remove", "--json", "--", id)
}

// List returns everything in a snapshot, including the folders above the one
// that was backed up.
func (r *Repo) List(ctx context.Context, snapshotID string) ([]Node, error) {
	return r.list(ctx, snapshotID)
}

// ListFolder returns what is in one folder of a snapshot, without what is in the folders
// there. The path is as from List, or "/". The error is NotInSnapshot if there is no such
// folder.
func (r *Repo) ListFolder(ctx context.Context, snapshotID, folder string) ([]Node, error) {
	folder = path.Clean("/" + folder)
	nodes, err := r.list(ctx, snapshotID, folder)
	if err != nil {
		return nil, err
	}
	// restic also lists the folder itself, and says nothing if it is not there.
	found := folder == "/"
	nodes = slices.DeleteFunc(nodes, func(n Node) bool {
		found = found || n.Path == folder && n.Type == "dir"
		return n.Path == folder || path.Dir(n.Path) != folder
	})
	if !found {
		return nil, notReported(NotInSnapshot, "there is no folder %s in the snapshot", folder)
	}
	return nodes, nil
}

func (r *Repo) list(ctx context.Context, snapshotID string, folders ...string) ([]Node, error) {
	if err := checkSnapshotID(snapshotID); err != nil {
		return nil, err
	}
	var nodes []Node
	var bad error
	err := r.R.Run(ctx, func(line []byte) {
		var n struct {
			Message string `json:"message_type"`
			Node
		}
		if err := json.Unmarshal(line, &n); err != nil {
			bad = err
		} else if n.Message == "node" {
			nodes = append(nodes, n.Node)
		}
	}, append([]string{"ls", "--json", "--", snapshotID}, folders...)...)
	if err := errors.Join(r.checkLost(ctx, err), bad); err != nil {
		return nil, err
	}
	return nodes, nil
}

var snapshotIDs = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// checkSnapshotID refuses what restic would read as another snapshot, such as
// "latest", which may belong to another folder.
func checkSnapshotID(id string) error {
	if !snapshotIDs.MatchString(id) {
		return fmt.Errorf("%q is not a snapshot ID", id)
	}
	return nil
}

// EscapePattern makes restic take a path literally in a pattern.
func EscapePattern(path string) string { return patternEscaper.Replace(path) }

// Windows has no escape character, and no backslash in names.
var patternEscaper = func() *strings.Replacer {
	pairs := []string{"*", "[*]", "?", "[?]", "[", "[[]"}
	if runtime.GOOS != "windows" {
		pairs = append(pairs, `\`, `\\`)
	}
	return strings.NewReplacer(pairs...)
}()

// CheckPattern returns an error if restic would refuse the exclude pattern. As restic
// does, it checks each name in the path by itself.
func CheckPattern(pattern string) error {
	if pattern == "" {
		return nil // which restic skips
	}
	for name := range strings.SplitSeq(filepath.ToSlash(filepath.Clean(pattern)), "/") {
		if _, err := filepath.Match(name, name); err != nil {
			return fmt.Errorf(`%q is not a valid pattern; a "[" needs a "]" after it, and "[[]" matches a "[" in a name`, pattern)
		}
	}
	return nil
}

// LeavesOutAll tells whether an exclude pattern leaves out all that could be in a folder: it
// matches the folder, one above it, or every name in it. As restic does, it compares name by
// name, and a pattern that does not begin at the top can begin anywhere.
func LeavesOutAll(pattern, folder string) bool {
	if pattern == "" {
		return false
	}
	names := func(path string) []string {
		path = filepath.ToSlash(filepath.Clean(path))
		if ignoreCase {
			path = strings.ToLower(path)
		}
		if path == "/" {
			return []string{""}
		}
		return strings.Split(path, "/")
	}
	wanted := slices.CompactFunc(names(pattern), func(a, b string) bool { return a == "**" && b == "**" })
	// Only a pattern that fits every name fits this one.
	all := append(names(folder), "\x01\x01\x01")
	if wanted[0] == "" {
		return matchesFrom(wanted, all)
	}
	for i := range all {
		if all[i] != "" && matchesFrom(wanted, all[i:]) {
			return true
		}
	}
	return false
}

// matchesFrom tells whether names begin with what the pattern says.
func matchesFrom(pattern, names []string) bool {
	if len(pattern) == 0 {
		return true
	}
	if pattern[0] == "**" {
		for i := range len(names) + 1 {
			if matchesFrom(pattern[1:], names[i:]) {
				return true
			}
		}
		return false
	}
	if len(names) == 0 {
		return false
	}
	ok, err := filepath.Match(pattern[0], names[0])
	return err == nil && ok && matchesFrom(pattern[1:], names[1:])
}

// ErrNotEmpty is why Restore does not begin.
var ErrNotEmpty = errors.New("is not empty")

// Restore restores the file or folder with the given path from List into
// targetDir, under its own name, and verifies the content. The path "" or "/"
// means the whole snapshot. targetDir must be empty or not exist. The error is
// LocalDiskFull if the disk with targetDir is full.
// Items of an *Error tells what failed, and Ended whether all the rest was restored. The error is ErrNotEmpty if nothing was done
// because targetDir has files.
func (r *Repo) Restore(ctx context.Context, snapshotID, item, targetDir string) (err error) {
	if err := checkSnapshotID(snapshotID); err != nil {
		return err
	}
	switch entries, err := os.ReadDir(targetDir); {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	case len(entries) > 0:
		return fmt.Errorf("%s %w", targetDir, ErrNotEmpty)
	}

	restored, ended := 0, false
	var items []string
	seen := map[string]bool{}
	defer func() {
		if e := (*Error)(nil); errors.As(err, &e) {
			e.Items, e.Ended = items, ended && e.ExitCode == 1
		}
	}()
	fileKind, fileMessage := Unknown, ""
	lost := ""
	err = r.run(ctx, func(m message) {
		switch m.Type {
		case "status", "summary":
			if m.Type == "summary" {
				restored, ended = m.TotalFiles, true
			}
			if r.OnRestore != nil {
				r.OnRestore(RestoreProgress{m.BytesRestored, m.TotalBytes})
			}
		case "error":
			if m.Item != "" && !seen[m.Item] {
				seen[m.Item] = true
				items = append(items, m.Item)
			}
			// restic's final message only counts these.
			kind := textKind(reason(m.Error.Message))
			if kind == TargetFull {
				kind = LocalDiskFull // a restore writes nothing to the target
			}
			// Data that is wrong says more than data that is missing.
			if wrong := strings.Contains(reason(fileMessage), wrongText); kind == Damaged && !wrong || kind == LocalDiskFull && fileKind == Unknown {
				fileKind, fileMessage = kind, m.Error.Message
			}
			if lost == "" && lostData.MatchString(m.Error.Message) {
				lost = m.Error.Message
			}
		}
	}, restoreArgs(snapshotID, item, "--verify", "--target="+targetDir)...)
	var e *Error
	if errors.As(err, &e) && e.ExitCode == 1 && e.Kind != Interrupted && fileKind != Unknown {
		return &Error{Kind: fileKind, ExitCode: e.ExitCode, Message: e.Message + "\n" + fileMessage,
			WrongData: strings.Contains(reason(fileMessage), wrongText)}
	}
	if err == nil && restored == 0 {
		return notReported(NotInSnapshot, "%s is not in the snapshot", path.Clean("/"+item))
	}
	if e != nil && e.Kind == TargetFull && strings.Contains(e.Message, targetDir) {
		e.Kind = LocalDiskFull
	}
	if e != nil && e.Kind == Unknown {
		if isNoPath(e) {
			e.Kind = NotInSnapshot
		} else if lost != "" {
			e.Message = lost
		}
	}
	return r.checkLost(ctx, err)
}

// restoreArgs returns the arguments to restore item, under its own name.
func restoreArgs(snapshotID, item string, options ...string) []string {
	args := append([]string{"restore", "--json"}, options...)
	parent, name := path.Split(path.Clean("/" + item))
	if name != "" {
		args = append(args, "--include=/"+EscapePattern(name))
	}
	return append(args, "--", snapshotID+":"+parent)
}

// isNoPath tells whether a restore found no folder with what was asked for.
func isNoPath(e *Error) bool {
	return strings.HasPrefix(e.Message, "path ") && reason(e.Message) == "not found"
}

// RestoreSize returns how many bytes of files Restore would write in targetDir. It reads the
// folders in the snapshot, but no files, and writes nothing.
func (r *Repo) RestoreSize(ctx context.Context, snapshotID, item, targetDir string) (size int64, err error) {
	if err := checkSnapshotID(snapshotID); err != nil {
		return 0, err
	}
	found := 0
	err = r.run(ctx, func(m message) {
		if m.Type == "summary" {
			found, size = m.TotalFiles, m.TotalBytes
		}
	}, restoreArgs(snapshotID, item, "--dry-run", "--target="+targetDir)...)
	var e *Error
	if errors.As(err, &e) && e.Kind == Unknown && isNoPath(e) {
		e.Kind = NotInSnapshot
	}
	if err == nil && found == 0 {
		return 0, notReported(NotInSnapshot, "%s is not in the snapshot", item)
	}
	return size, r.checkLost(ctx, err)
}

// CannotLock tells whether restic stopped as the target is full, or does not let this person
// write, so that it got no lock. It can still read with Runner.NoLock. A target that did not
// answer is not meant, as it may take the lock the next time.
func CannotLock(err error) bool {
	var e *Error
	if !errors.As(err, &e) || !strings.HasPrefix(e.Message, "unable to create lock in backend: ") {
		return false
	}
	first, _, _ := strings.Cut(e.Message, "\n") // what ssh wrote comes after it
	why := strings.ToLower(reason(first))
	if textKind(why) == TargetFull {
		return true
	}
	// An SFTP server has no code for a full disk. That of OpenSSH then says only "Failure".
	for _, text := range []string{"permission denied", "read-only file system", "(ssh_fx_failure)"} {
		if strings.Contains(why, text) {
			return true
		}
	}
	return slices.ContainsFunc(systemRefusals, func(refused error) bool { return strings.HasSuffix(why, strings.ToLower(refused.Error())) })
}

// checkLost returns err as Damaged if it is about a missing data file, unless the
// whole repository is out of reach, such as on a disk that was unplugged.
func (r *Repo) checkLost(ctx context.Context, err error) error {
	var e *Error
	if !errors.As(err, &e) || e.Kind != Unknown || !lostData.MatchString(e.Message) {
		return err
	}
	if err := r.Open(ctx); err != nil {
		return err
	}
	e.Kind = Damaged
	return err
}

// run calls onMessage, which may be nil, with each JSON object that restic prints.
func (r *Repo) run(ctx context.Context, onMessage func(message), args ...string) error {
	return r.R.Run(ctx, func(line []byte) {
		var m message
		if onMessage != nil && json.Unmarshal(line, &m) == nil {
			onMessage(m)
		}
	}, args...)
}

// array stores the JSON array that restic prints in v. It returns the end of
// stderr.
func (r *Repo) array(ctx context.Context, v any, args ...string) (stderr string, err error) {
	var array []byte
	stderr, err = r.R.run(ctx, "", func(line []byte) {
		if bytes.HasPrefix(line, []byte("[")) {
			array = bytes.Clone(line)
		}
	}, args...)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(array, v); err != nil {
		return "", fmt.Errorf("restic %s: %w", args[0], err)
	}
	return stderr, nil
}

// runUnlocked is run with retryLocked.
func (r *Repo) runUnlocked(ctx context.Context, onMessage func(message), args ...string) error {
	return r.retryLocked(ctx, func() error { return r.run(ctx, onMessage, args...) })
}

// retryLocked calls f, and once more if the repository is locked, after removing
// locks whose process is gone.
func (r *Repo) retryLocked(ctx context.Context, f func() error) error {
	err := f()
	if KindOf(err) != Locked {
		return err
	}
	if err := r.R.Run(ctx, nil, "unlock", "--json"); err != nil {
		return err
	}
	return f()
}

// needMachine stops restic from using the host name, or every machine's
// snapshots, when there is no ID.
func (r *Repo) needMachine() error {
	if r.Machine == "" {
		return errors.New("the machine ID is missing")
	}
	return nil
}

// notReported is a failure that restic did not report.
func notReported(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, ExitCode: -1, Message: fmt.Sprintf(format, args...)}
}

// Resolve returns the path under which restic stores folder. restic would save
// only the link if folder is a symbolic link, so that is followed. Links above
// it are kept, as restic does.
func Resolve(folder string) (string, error) {
	folder, err := filepath.Abs(folder)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(folder)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return folder, nil
	}
	return filepath.EvalSymlinks(folder)
}

func samePath(a, b string) bool {
	return sameName(filepath.Clean(a), filepath.Clean(b))
}

func sameName(a, b string) bool {
	return a == b || ignoreCase && strings.EqualFold(a, b)
}
