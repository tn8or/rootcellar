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

	"github.com/tn8or/rootcellar/internal/restic"
)

const maxTrialSize = 100_000_000 // bytes

// Trial restores a random file from the newest snapshot of a random folder, and
// checks it. The file goes to a new folder in tmp, or in the system's temporary
// folder if tmp is "", and is removed again. pick returns a number from 0 up to,
// but not including, n.
//
// The error is Damaged only if the repository does not give what it says it has.
// Nothing to pick is not an error.
func Trial(ctx context.Context, r Repo, pick func(n int) int, tmp string) error {
	snapshots, err := r.Snapshots(ctx, "")
	if err != nil {
		return err
	}
	var newest []restic.Snapshot // of each folder
	for _, s := range slices.Backward(snapshots) {
		if !slices.ContainsFunc(newest, func(n restic.Snapshot) bool { return slices.Equal(n.Paths, s.Paths) }) {
			newest = append(newest, s)
		}
	}
	for len(newest) > 0 {
		i := pick(len(newest))
		s := newest[i]
		newest = slices.Delete(newest, i, i+1)
		files, err := r.List(ctx, s.ID)
		if err != nil {
			return err
		}
		files = slices.DeleteFunc(files, func(n restic.Node) bool { return n.Type != "file" || n.Size > maxTrialSize })
		if len(files) > 0 {
			return tryFile(ctx, r, s, files[pick(len(files))], tmp)
		}
	}
	return nil
}

func tryFile(ctx context.Context, r Repo, s restic.Snapshot, file restic.Node, tmp string) (err error) {
	dir, err := os.MkdirTemp(tmp, "rootcellar-trial-*") // with mode 0700
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	damaged := func(what string) error {
		return &restic.Error{Kind: restic.Damaged, ExitCode: -1,
			Message: fmt.Sprintf("trial restore of %s from snapshot %s: %s", file.Path, s.ID, what)}
	}
	target := filepath.Join(dir, "restored")
	err = r.Restore(ctx, s.ID, file.Path, target)
	switch restic.KindOf(err) {
	case restic.NotInSnapshot:
		return damaged("the file is listed, but cannot be restored")
	case restic.TargetFull:
		// Not the target of the backups, which TargetFull means elsewhere.
		return fmt.Errorf("the trial restore had no room in the temporary folder: %v", err)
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
		return damaged(fmt.Sprintf("got %d bytes instead of %d", info.Size(), file.Size))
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
		return damaged("the content differs from the original, which has not changed")
	}
	return nil
}

// hashOriginal returns the hash of the file that was backed up. It returns false
// if that has changed, is gone or cannot be read.
func hashOriginal(s restic.Snapshot, file restic.Node) (sum [sha256.Size]byte, ok bool) {
	if len(s.Paths) != 1 {
		return sum, false
	}
	original := restic.LocalPath(s.Paths[0], file.Path)
	unchanged := func() bool {
		info, err := os.Lstat(original)
		return err == nil && info.Mode().IsRegular() && info.Size() == file.Size && info.ModTime().Equal(file.ModTime)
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
