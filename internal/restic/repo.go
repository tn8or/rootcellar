// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ignoreCase is set where the usual file systems ignore letter case in names:
// NTFS, and APFS as macOS sets it up.
const ignoreCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// Repo is one machine's use of a repository.
type Repo struct {
	R       *Runner
	Machine string // a fixed ID, passed as --host, so that a new host name changes nothing
}

// FileError is a file or folder that could not be read.
type FileError struct{ Path, Message string }

// BackupResult describes a saved snapshot.
type BackupResult struct {
	SnapshotID             string
	FilesNew, FilesChanged int
	BytesAdded             int64 // to the repository, after compression
	Unreadable             []FileError
}

// Snapshot is a saved snapshot.
type Snapshot struct {
	ID    string    `json:"id"`
	Time  time.Time `json:"time"`
	Paths []string  `json:"paths"`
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
	SnapshotID   string `json:"snapshot_id"`
	FilesNew     int    `json:"files_new"`
	FilesChanged int    `json:"files_changed"`
	BytesAdded   int64  `json:"data_added_packed"`

	// summary of a restore
	TotalFiles int `json:"total_files"`
}

// Init creates the repository.
func (r *Repo) Init(ctx context.Context) error {
	return r.R.Run(ctx, nil, "init", "--json")
}

// Open checks that the repository exists and that the password opens it.
func (r *Repo) Open(ctx context.Context) error {
	return r.R.Run(ctx, nil, "cat", "--json", "config")
}

// Backup saves a snapshot of folder. Files that cannot be read are listed in the
// result and are not an error, but folder itself is. excludes are restic
// patterns; one with a full path must use the path that resolve returns.
func (r *Repo) Backup(ctx context.Context, folder string, excludes []string) (BackupResult, error) {
	if err := r.needMachine(); err != nil {
		return BackupResult{}, err
	}
	if _, err := os.Stat(folder); errors.Is(err, fs.ErrNotExist) {
		return BackupResult{}, notRun(SourceMissing, "%v", err)
	} else if err != nil {
		return BackupResult{}, notRun(SourceUnreadable, "%v", err)
	}
	folder, err := resolve(folder)
	if err != nil {
		return BackupResult{}, notRun(SourceUnreadable, "%v", err)
	}

	args := []string{"backup", "--json", "--host=" + r.Machine}
	// Not through a file: restic expands $VAR, trims spaces and skips lines
	// with # there.
	exclude := "--exclude="
	if ignoreCase {
		exclude = "--iexclude="
	}
	for _, pattern := range excludes {
		args = append(args, exclude+pattern)
	}

	var res BackupResult
	var rootError string
	err = r.run(ctx, func(m message) {
		switch {
		case m.Type == "summary":
			res.SnapshotID, res.BytesAdded = m.SnapshotID, m.BytesAdded
			res.FilesNew, res.FilesChanged = m.FilesNew, m.FilesChanged
		// The same errors also come during "scan".
		case m.Type == "error" && m.During == "archival":
			res.Unreadable = append(res.Unreadable, FileError{m.Item, m.Error.Message})
			if samePath(m.Item, folder) {
				rootError = m.Error.Message
			}
		}
	}, append(args, "--", folder)...)

	var e *Error
	switch {
	case errors.As(err, &e) && (e.ExitCode != 3 || e.Kind == Interrupted):
		return BackupResult{}, err
	case rootError != "":
		return res, &Error{Kind: SourceUnreadable, ExitCode: 3, Message: rootError}
	case res.SnapshotID == "":
		return BackupResult{}, notRun(Unknown, "backup reported no snapshot")
	}
	return res, nil
}

// Snapshots returns this machine's snapshots of folder, or of every folder if it
// is "", oldest first.
func (r *Repo) Snapshots(ctx context.Context, folder string) ([]Snapshot, error) {
	if err := r.needMachine(); err != nil {
		return nil, err
	}
	var all []Snapshot
	if err := r.array(ctx, &all, "snapshots", "--json", "--host="+r.Machine); err != nil {
		return nil, err
	}
	if folder != "" {
		// A folder that is gone keeps the path it was given.
		stored, err := resolve(folder)
		if err != nil {
			stored = folder
		}
		all = slices.DeleteFunc(all, func(s Snapshot) bool {
			return !slices.ContainsFunc(s.Paths, func(p string) bool { return samePath(p, stored) })
		})
	}
	slices.SortStableFunc(all, func(a, b Snapshot) int { return a.Time.Compare(b.Time) })
	return all, nil
}

// Forget removes this machine's old snapshots. It keeps all from keepAllDays and
// one a month from the keepMonthly months before that, counted from the newest
// snapshot of each folder.
func (r *Repo) Forget(ctx context.Context, keepAllDays, keepMonthly int) error {
	if err := r.needMachine(); err != nil {
		return err
	}
	return r.runUnlocked(ctx, "forget", "--json", "--host="+r.Machine, "--group-by=host,paths",
		fmt.Sprintf("--keep-within=%dd", keepAllDays),
		fmt.Sprintf("--keep-within-monthly=%dm%dd", keepMonthly, keepAllDays))
}

// Prune frees the space that no snapshot uses.
func (r *Repo) Prune(ctx context.Context) error {
	return r.runUnlocked(ctx, "prune", "--json")
}

// Check looks for damage. It reads readPercent of the data; with 0 it only
// checks that the files are there and fit together.
func (r *Repo) Check(ctx context.Context, readPercent int) error {
	args := []string{"check", "--json"}
	if readPercent > 0 {
		args = append(args, "--read-data-subset="+strconv.Itoa(readPercent)+"%")
	}
	var dropped, damaged bool
	err := r.run(ctx, func(m message) {
		dropped = dropped || strings.Contains(m.Text, "ssh command exited")
		damaged = damaged || strings.Contains(m.Text, "ciphertext verification failed")
	}, args...)
	// restic also calls files damaged that it could not fetch.
	var e *Error
	if errors.As(err, &e) && e.Kind == Damaged && dropped && !damaged {
		return &Error{Kind: Offline, ExitCode: e.ExitCode, Message: "the connection was lost during the check"}
	}
	return err
}

// AddKey adds a password. user is a label that Keys returns.
func (r *Repo) AddKey(ctx context.Context, user, password string) error {
	// restic trims the file, so the key would get another password.
	if password == "" || strings.TrimSpace(password) != password {
		return errors.New("a repository password must not be empty or start or end with white space")
	}
	f, err := os.CreateTemp("", "rootcellar-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(password)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return r.R.Run(ctx, nil, "key", "add", "--json", "--host="+r.Machine, "--user="+user, "--new-password-file="+f.Name())
}

// Keys returns the passwords that open the repository.
func (r *Repo) Keys(ctx context.Context) ([]Key, error) {
	var keys []Key
	err := r.array(ctx, &keys, "key", "list", "--json")
	return keys, err
}

// RemoveKey removes a key. restic refuses to remove the one in use.
func (r *Repo) RemoveKey(ctx context.Context, id string) error {
	return r.R.Run(ctx, nil, "key", "remove", "--json", "--", id)
}

// List returns everything in a snapshot, including the folders above the one
// that was backed up.
func (r *Repo) List(ctx context.Context, snapshotID string) ([]Node, error) {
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
	}, "ls", "--json", "--", snapshotID)
	if err := errors.Join(err, bad); err != nil {
		return nil, err
	}
	return nodes, nil
}

// escapePattern makes restic take a file name literally in a pattern. Windows
// has no escape character, and no backslash in names.
var escapePattern = func() *strings.Replacer {
	pairs := []string{"*", "[*]", "?", "[?]", "[", "[[]"}
	if runtime.GOOS != "windows" {
		pairs = append(pairs, `\`, `\\`)
	}
	return strings.NewReplacer(pairs...)
}()

// Restore restores the file or folder with the given path from List into
// targetDir, under its own name, and verifies the content. The path "" or "/"
// means the whole snapshot. targetDir must be empty or not exist.
func (r *Repo) Restore(ctx context.Context, snapshotID, item, targetDir string) error {
	switch entries, err := os.ReadDir(targetDir); {
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	case len(entries) > 0:
		return fmt.Errorf("%s is not empty", targetDir)
	}

	args := []string{"restore", "--json", "--verify", "--target=" + targetDir}
	item = path.Clean("/" + item)
	parent, name := path.Split(item)
	if name != "" {
		args = append(args, "--include=/"+escapePattern.Replace(name))
	}
	restored := 0
	fileKind, fileMessage := Unknown, ""
	err := r.run(ctx, func(m message) {
		switch m.Type {
		case "summary":
			restored = m.TotalFiles
		case "error":
			// restic's final message only counts these.
			kind := textKind(reason(m.Error.Message))
			if kind == Damaged || kind == TargetFull && fileKind == Unknown {
				fileKind, fileMessage = kind, m.Error.Message
			}
		}
	}, append(args, "--", snapshotID+":"+parent)...)
	var e *Error
	if errors.As(err, &e) && e.ExitCode == 1 && e.Kind != Interrupted && fileKind != Unknown {
		return &Error{Kind: fileKind, ExitCode: e.ExitCode, Message: e.Message + "\n" + fileMessage}
	}
	if err == nil && restored == 0 {
		return notRun(Unknown, "%s is not in the snapshot", item)
	}
	return err
}

// run calls onMessage with each JSON object that restic prints.
func (r *Repo) run(ctx context.Context, onMessage func(message), args ...string) error {
	return r.R.Run(ctx, func(line []byte) {
		var m message
		if json.Unmarshal(line, &m) == nil {
			onMessage(m)
		}
	}, args...)
}

// array stores the JSON array that restic prints in v.
func (r *Repo) array(ctx context.Context, v any, args ...string) error {
	var array []byte
	err := r.R.Run(ctx, func(line []byte) {
		if bytes.HasPrefix(line, []byte("[")) {
			array = bytes.Clone(line)
		}
	}, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(array, v); err != nil {
		return fmt.Errorf("restic %s: %w", args[0], err)
	}
	return nil
}

// runUnlocked runs restic, and once more if the repository is locked, after
// removing locks whose process is gone.
func (r *Repo) runUnlocked(ctx context.Context, args ...string) error {
	err := r.R.Run(ctx, nil, args...)
	if KindOf(err) != Locked {
		return err
	}
	if err := r.R.Run(ctx, nil, "unlock", "--json"); err != nil {
		return err
	}
	return r.R.Run(ctx, nil, args...)
}

// needMachine stops restic from using the host name, or every machine's
// snapshots, when there is no ID.
func (r *Repo) needMachine() error {
	if r.Machine == "" {
		return errors.New("the machine ID is missing")
	}
	return nil
}

// notRun is a failure that restic did not report.
func notRun(kind Kind, format string, args ...any) error {
	return &Error{Kind: kind, ExitCode: -1, Message: fmt.Sprintf(format, args...)}
}

// resolve returns the path under which restic stores folder. restic would save
// only the link if folder is a symbolic link, so that is followed. Links above
// it are kept, as restic does.
func resolve(folder string) (string, error) {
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
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || ignoreCase && strings.EqualFold(a, b)
}
