// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tn8or/rootcellar/internal/restic"
)

const (
	maxTrialSize = 100_000_000 // bytes
	tempPrefix   = "rootcellar-trial-"
)

// Trial restores a random file from the newest snapshot of a random folder, and
// checks it. It runs after a backup, so there must be a snapshot. The file goes to
// a new folder in tmp, or in the system's temporary folder if tmp is "", and is
// removed again. pick returns a number from 0 up to, but not including, n.
//
// The error is Damaged only if the repository does not give what it should have.
// Snapshots with nothing to pick are not an error.
func Trial(ctx context.Context, r Repo, pick func(n int) int, tmp string) error {
	removeLeftovers(tmp)
	snapshots, err := r.Snapshots(ctx, "")
	if err != nil {
		return err
	}
	if len(snapshots) == 0 {
		return &restic.Error{Kind: restic.Damaged, ExitCode: -1, Message: "trial restore: this machine's snapshots are gone from the repository"}
	}
	newest := newestSnapshots(snapshots, time.Now())
	for len(newest) > 0 {
		i := pick(len(newest))
		s := newest[i]
		newest = slices.Delete(newest, i, i+1)
		files, err := r.List(ctx, s.ID)
		if err != nil {
			return err
		}
		files = slices.DeleteFunc(files, func(n restic.Node) bool { return !canTry(n) })
		if len(files) > 0 {
			return tryFile(ctx, r, s, files[pick(len(files))], tmp)
		}
	}
	return nil
}

// newestSnapshots returns one snapshot for each folder, given all of them, oldest
// first. One from the future was made while the clock was wrong. It would be the
// newest for years, so it is used only if the folder has no other.
func newestSnapshots(snapshots []restic.Snapshot, now time.Time) []restic.Snapshot {
	var newest []restic.Snapshot
	for _, s := range slices.Backward(snapshots) {
		i := slices.IndexFunc(newest, func(n restic.Snapshot) bool { return slices.Equal(n.Paths, s.Paths) })
		if i < 0 {
			newest = append(newest, s)
		} else if newest[i].Time.After(now) && !s.Time.After(now) {
			newest[i] = s
		}
	}
	return newest
}

// canTry tells whether a restore of n proves something.
func canTry(n restic.Node) bool {
	// An empty file has no data in the repository. A name that is not UTF-8 comes
	// with U+FFFD instead, which does not lead back to the file.
	return n.Type == "file" && n.Size > 0 && n.Size <= maxTrialSize && !strings.ContainsRune(n.Path, utf8.RuneError)
}

// removeLeftovers removes the folders in tmp of trials that were cut off, such as
// by a flat battery. They hold the user's files. What cannot be removed, such as
// another user's, is left.
func removeLeftovers(tmp string) {
	if tmp == "" {
		tmp = os.TempDir()
	}
	entries, _ := os.ReadDir(tmp)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), tempPrefix) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > day {
			os.RemoveAll(filepath.Join(tmp, e.Name()))
		}
	}
}

func tryFile(ctx context.Context, r Repo, s restic.Snapshot, file restic.Node, tmp string) (err error) {
	dir, err := os.MkdirTemp(tmp, tempPrefix+"*") // with mode 0700
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	damaged := func(wrongData bool, what string) error {
		return &restic.Error{Kind: restic.Damaged, ExitCode: -1, WrongData: wrongData,
			Message: fmt.Sprintf("trial restore of %s from snapshot %s: %s", file.Path, s.ID, what)}
	}
	target := filepath.Join(dir, "restored")
	err = r.Restore(ctx, s.ID, file.Path, target)
	if restic.KindOf(err) == restic.NotInSnapshot {
		return damaged(false, "the file is listed, but cannot be restored")
	}
	if err != nil {
		return err
	}

	restored := filepath.Join(target, path.Base(file.Path))
	info, err := os.Stat(restored)
	if err != nil {
		return err
	}
	if info.Size() != file.Size {
		return damaged(true, fmt.Sprintf("got %d bytes instead of %d", info.Size(), file.Size))
	}
	want, ok := hashOriginal(s, file)
	if !ok {
		return nil
	}
	got, err := hash(restored)
	if err != nil {
		return err
	}
	if got != want {
		return damaged(true, "the content differs from the original, which has not changed")
	}
	return nil
}

// hashOriginal returns the hash of the file that was backed up. It returns false
// if that has changed, is gone or cannot be read. Programs can keep the
// modification time when they change a file, but not the change time. Windows does
// not tell us that, so there the check that Restore does must be enough.
func hashOriginal(s restic.Snapshot, file restic.Node) (sum [sha256.Size]byte, ok bool) {
	if len(s.Paths) != 1 {
		return sum, false
	}
	original := restic.LocalPath(s.Paths[0], file.Path)
	unchanged := func() bool {
		info, err := os.Lstat(original)
		if err != nil || !info.Mode().IsRegular() || info.Size() != file.Size || !info.ModTime().Equal(file.ModTime) {
			return false
		}
		changed, ok := changeTime(info)
		return ok && changed.Equal(file.ChangeTime)
	}
	if !unchanged() {
		return sum, false
	}
	sum, err := hash(original)
	// It may have changed while it was read.
	return sum, err == nil && unchanged()
}

func hash(name string) (sum [sha256.Size]byte, err error) {
	f, err := os.Open(name)
	if err != nil {
		return sum, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return sum, err
	}
	return [sha256.Size]byte(h.Sum(nil)), nil
}
