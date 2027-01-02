// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
)

// OldBackups is what there are backups of, for a person who wants to delete some.
type OldBackups struct {
	Folders []OldFolder `json:"folders"` // in the order of History
	Partly  bool        `json:"partly"`  // some backups could not be read, so none can be deleted
}

// OldFolder is a folder that one computer has backed up.
type OldFolder struct {
	ID       string `json:"id"`       // for DeleteBackups
	Folder   string `json:"folder"`   // these three as in HistoryFolder
	Other    bool   `json:"other"`    //
	Computer string `json:"computer"` //
	Count    int    `json:"count"`    // how many backups there are
	Oldest   int64  `json:"oldest"`   // when it began, in milliseconds
	Newest   int64  `json:"newest"`   // the same
	InUse    bool   `json:"inUse"`    // it is still backed up here, so its backups cannot be deleted
}

// Deleted is what DeleteBackups has done.
type Deleted struct {
	Count int `json:"count"`
	// Paused tells that the cleanup is paused after damage, so that no space is freed.
	Paused bool `json:"paused"`
}

const deletedNothing = "Nothing was deleted."

// OldBackups returns which backups there are, and which of them can be deleted. It changes
// nothing.
func (a *App) OldBackups(ctx context.Context) (_ OldBackups, err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return OldBackups{}, historyError(ctx, err)
	}
	s, repo, done, err := c.reader()
	defer done()
	if err != nil {
		return OldBackups{}, a.withCommand(c, historyError(ctx, err))
	}
	var all []restic.Snapshot
	err = s.readAnyway(repo, func() (err error) {
		all, err = repo.AllSnapshots(ctx)
		return err
	})
	if ctx.Err() != nil || err != nil && len(all) == 0 {
		return OldBackups{}, historyError(ctx, cmp.Or(err, ctx.Err()))
	}
	byID := map[string]restic.Snapshot{}
	for _, snapshot := range all {
		byID[snapshot.ID] = snapshot
	}
	out, deletable := OldBackups{Folders: []OldFolder{}, Partly: err != nil}, map[string][]restic.Snapshot{}
	for _, h := range byFolder(all, repo.Machine, "", a.now()) {
		f := OldFolder{Folder: c.backedUpForApp(h.Folder), Other: h.Other, Computer: h.Computer, Count: len(h.Backups),
			Oldest: h.Backups[0].Began, Newest: h.Backups[0].Began, InUse: !h.Other && backedUpNow(s.cfg, h.Folder)}
		// The machine is a part of it, as two can have a folder with the same path.
		f.ID = byID[h.Backups[0].ID].Machine + ":" + h.Path
		for _, b := range h.Backups {
			f.Oldest, f.Newest = min(f.Oldest, b.Began), max(f.Newest, b.Began)
			deletable[f.ID] = append(deletable[f.ID], byID[b.ID])
		}
		out.Folders = append(out.Folders, f)
	}
	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	a.history.deletable = deletable
	return out, nil
}

// backedUpNow tells whether folder, from a snapshot of this computer, is one of those that are
// backed up.
func backedUpNow(cfg *config.Config, folder string) bool {
	return slices.ContainsFunc(cfg.Folders, func(f config.Folder) bool { return isFolder(folder, f.Path) })
}

// isFolder tells whether folder, from a snapshot, is the one with this path in the configuration.
func isFolder(folder, path string) bool {
	item, ok := itemIn(folder, path)
	return ok && item == itemPath(folder)
}

// DeleteBackups deletes the backups of a folder from OldBackups, all those that it had then and
// no other ones. id is that of the folder. code must be the recovery code, so that this is not
// done by accident, or by somebody else who uses the computer. It cannot be undone.
func (a *App) DeleteBackups(ctx context.Context, id, code string) (_ Deleted, err error) {
	defer a.shown(&err)
	a.history.mu.Lock()
	chosen := a.history.deletable[id]
	a.history.mu.Unlock()
	if len(chosen) == 0 {
		return Deleted{}, &AppError{"not-listed", "This window does not know those backups any more. " + deletedNothing, "Go back, and choose them from the list again."}
	}
	if strings.TrimSpace(code) == "" {
		return Deleted{}, &AppError{"wrong-code", "No recovery code was typed. " + deletedNothing, "Type or paste the recovery code."}
	}
	c, err := a.call(ctx)
	if err != nil {
		return Deleted{}, deleteError(ctx, err)
	}
	s, repo, done, err := c.reader()
	defer done()
	if err != nil {
		return Deleted{}, a.withCommand(c, deleteError(ctx, err))
	}
	// The configuration can have changed since the list was made.
	own := repo.Machine == "" || chosen[0].Machine == repo.Machine
	var ids []string
	for _, snapshot := range chosen {
		for _, folder := range snapshot.Paths {
			if own && backedUpNow(s.cfg, folder) {
				return Deleted{}, &AppError{"in-use", "This folder is still backed up. " + deletedNothing, "Remove it from what is backed up first, and save that."}
			}
		}
		if len(snapshot.Paths) != 1 { // which only another program makes
			return Deleted{}, &AppError{"shared", "Some of these backups have other folders in them too, which would be lost. " + deletedNothing, "Ask the person who helps you with Rootcellar."}
		}
		ids = append(ids, snapshot.ID)
	}
	if err := s.steps().CheckCode(ctx, code); restic.KindOf(err) == restic.WrongPassword {
		return Deleted{}, &AppError{"wrong-code", "That is not the recovery code of these backups. " + deletedNothing, "Check it and try again. It is seven groups of four characters."}
	} else if err != nil {
		return Deleted{}, deleteError(ctx, engine.BlameTarget(s.cfg.Target, err))
	}
	if _, err := repo.AllSnapshots(ctx); err != nil { // one that cannot be read may be a sign of damage
		return Deleted{}, deleteError(ctx, engine.BlameTarget(s.cfg.Target, err))
	}
	left, err := repo.RemoveSnapshots(ctx, ids)
	if err != nil {
		slog.Warn("old backups could not be deleted", "left", left, "of", len(ids), "error", err)
		e := deleteError(ctx, engine.BlameTarget(s.cfg.Target, err))
		if restic.KindOf(err) != restic.Locked || left != len(ids) {
			e.Text = strings.TrimSuffix(e.Text, deletedNothing) + "Some of the backups may be deleted already."
		}
		return Deleted{}, e
	}
	// What is remembered about the folder is from backups that are gone.
	if own {
		for path := range s.state.Folders {
			if isFolder(chosen[0].Paths[0], path) {
				if err := c.dir.RequestForget(path); err != nil {
					slog.Warn("the background job cannot be told that backups were deleted", "error", err)
				}
			}
		}
	}
	a.history.mu.Lock()
	defer a.history.mu.Unlock()
	delete(a.history.deletable, id)
	return Deleted{Count: len(ids), Paused: s.state.CleanupPaused}, nil
}

// deleteError is err for the person, when nothing was deleted.
func deleteError(ctx context.Context, err error) *AppError {
	if restic.KindOf(err) == restic.Locked {
		return &AppError{"locked", "The backups are in use just now, as by a backup that runs. " + deletedNothing, "Wait until the backup is done, and try again."}
	}
	if restic.KindOf(err) == restic.KeptByTarget {
		return &AppError{"kept", "The storage has a rule against deletion. " + deletedNothing, "To delete old backups, take the rule away at the storage provider first."}
	}
	e := *historyError(ctx, err)
	switch e.Code {
	case "damaged", "cleanup":
		e.Text, e.Do = "Some of the backups cannot be read.", "Nothing should be deleted before it is known why. Ask the person who helps you with Rootcellar."
	}
	e.Text = fmt.Sprintf("%s %s", strings.TrimSpace(e.Text), deletedNothing)
	return &e
}
