// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
)

const shortIDLength = 8

// listSnapshots returns every snapshot that can be read, and an error if some cannot.
func (c *call) listSnapshots(repo *restic.Repo) (all []restic.Snapshot, err error) {
	err = c.reading(repo, func() (err error) {
		all, err = repo.AllSnapshots(c.ctx)
		return err
	})
	return all, err
}

// allSnapshots returns every snapshot. If some cannot be read, the user is told, and
// gets the others.
func (c *call) allSnapshots(repo *restic.Repo) ([]restic.Snapshot, error) {
	all, err := c.listSnapshots(repo)
	if len(all) == 0 {
		if err == nil {
			err = errors.New("there are no backups yet")
		}
		return nil, err
	}
	if err != nil {
		fmt.Fprintf(c.Err, "Warning: some backups are not shown or used, as they cannot be read: %v\n\n", err)
	}
	return all, nil
}

func (c *call) snapshots() error {
	given, err := c.expandItem(c.args[0])
	if err != nil {
		return err
	}
	repo, done, err := c.openToRead()
	defer done()
	if err != nil {
		return err
	}
	all, err := c.allSnapshots(repo)
	if err != nil {
		return err
	}
	found := slices.DeleteFunc(slices.Clone(all), func(s restic.Snapshot) bool {
		return !slices.ContainsFunc(s.Paths, func(folder string) bool {
			item, ok := itemIn(folder, given)
			return ok && item == itemPath(folder)
		})
	})
	if len(found) == 0 {
		return fmt.Errorf("there are no backups of %s. There are of:\n%s", c.args[0], folderList(all))
	}
	// Which computer only matters if there is more than one.
	marked := slices.ContainsFunc(found, func(s restic.Snapshot) bool {
		return s.Machine != found[0].Machine || repo.Machine != "" && s.Machine != repo.Machine
	})
	line := func(id, time, files, computer string) {
		if !marked {
			computer = ""
		}
		c.say("%s", strings.TrimRight(fmt.Sprintf("%-*s  %-28s  %-9s  %s", shortIDLength, id, time, files, computer), " "))
	}
	line("Snapshot", "Time", "Files", "Computer")
	for _, s := range found {
		files := "unknown"
		if s.Summary != nil {
			files = fmt.Sprint(s.Summary.Files)
		}
		line(shortID(s), s.Time.Local().Format(timeFormat), files, computer(s, repo.Machine))
	}
	return nil
}

func shortID(s restic.Snapshot) string { return s.ID[:min(shortIDLength, len(s.ID))] }

// computer tells which one made a backup. own is the ID of this one, or "" if that is
// not known.
func computer(s restic.Snapshot, own string) string {
	short := []rune(s.Machine)
	name := string(short[:min(shortIDLength, len(short))])
	switch own {
	case "":
		return "computer " + name
	case s.Machine:
		return "this computer"
	}
	return "another computer (" + name + ")"
}

// folderList writes the folders that are in the snapshots, as they are in a listing.
func folderList(all []restic.Snapshot) string {
	var folders []string
	for _, s := range all {
		for _, f := range s.Paths {
			if line := "  " + f; !slices.Contains(folders, line) {
				folders = append(folders, line)
			}
		}
	}
	return strings.Join(folders, "\n")
}

func (c *call) restore() error {
	if c.to == "" {
		return usageError("--to is needed, with a new folder for what is restored")
	}
	target, err := c.localPath(c.to)
	if err != nil {
		return err
	}
	given, err := c.expandItem(c.args[1])
	if err != nil {
		return err
	}
	repo, done, err := c.openToRead()
	defer done()
	if err != nil {
		return err
	}
	all, err := c.allSnapshots(repo)
	if err != nil {
		return err
	}
	sources, err := findSources(all, c.args[0], given, time.Now())
	if several := (*severalComputers)(nil); errors.As(err, &several) {
		return notedError{err, chooseSnapshot(several.newest, repo.Machine, c.args[1], target)}
	} else if err != nil {
		return err
	}

	_, statErr := os.Stat(target)
	restoreItem := func(src source, item string) error {
		return c.reading(repo, func() error { return repo.Restore(c.ctx, src.snapshot.ID, item, target) })
	}
	for _, src := range sources {
		item := src.item
		err = restoreItem(src, item)
		if restic.KindOf(err) == restic.NotInSnapshot && paths.IgnoreCase {
			// restic wants the letter case that the name has in the snapshot.
			if item = stored(c.ctx, repo, src); item != "" {
				err = restoreItem(src, item)
			}
		}
		if restic.KindOf(err) == restic.NotInSnapshot {
			if errors.Is(statErr, os.ErrNotExist) {
				os.Remove(target) // restic may have made it
			}
			continue
		}
		if errors.Is(err, restic.ErrNotEmpty) {
			return notedError{err, "Nothing was changed. Use a new or empty folder with --to."}
		} else if err != nil {
			return notedError{err, restoreNote(err, target)}
		}
		restored := filepath.Join(target, path.Base(item))
		c.say("Restored %s\n  from the backup of %s (snapshot %s)\n  to %s", c.args[1],
			src.snapshot.Time.Local().Format(timeFormat), shortID(src.snapshot), restored)
		switch files, err := countFiles(target); {
		case err != nil: // it was restored, but cannot be counted
		case files == 0:
			c.say("\nThere were NO FILES to restore, as the folder was empty when it was backed up.\n\"rootcellar snapshots\" lists other backups.")
		default:
			c.say("  with %s", count(files, "file"))
		}
		return nil
	}
	if c.args[0] == latest {
		return fmt.Errorf(`%s is not in the newest backup. "rootcellar snapshots" lists the older ones`, c.args[1])
	}
	return fmt.Errorf("%s is not in the snapshot %s", c.args[1], c.args[0])
}

// chooseSnapshot tells how to restore from one of the snapshots.
func chooseSnapshot(newest []restic.Snapshot, own, item, target string) string {
	var b strings.Builder
	b.WriteString("Nothing was restored. The newest backup from each computer is:\n\n")
	for _, s := range newest {
		fmt.Fprintf(&b, "  %s  %-28s  %s\n", shortID(s), s.Time.Local().Format(timeFormat), computer(s, own))
	}
	fmt.Fprintf(&b, "\nIf this computer replaces another one, your files are in the backup from that. Use\nthe ID of the one that you want:\n\n  rootcellar restore <snapshot> \"%s\" --to \"%s\"\n\n\"rootcellar snapshots\" lists the older ones.", item, target)
	return b.String()
}

// countFiles returns how many files and links are below folder.
func countFiles(folder string) (n int, err error) {
	err = filepath.WalkDir(folder, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	})
	return n, err
}

const failedListed = 20 // files, after a restore

// restoreNote tells what is in target after a restore that failed, and what to do.
func restoreNote(err error, target string) string {
	var failed *restic.Error
	errors.As(err, &failed)
	kind := restic.KindOf(err)
	advice := alert.Advice(err)
	if kind == restic.Damaged {
		advice = "The backup is damaged, but another snapshot may have a good copy. \"rootcellar snapshots\" lists them."
	}
	if entries, _ := os.ReadDir(target); len(entries) == 0 {
		return strings.TrimSpace("Nothing was restored. " + advice)
	}

	var b strings.Builder
	switch {
	case failed != nil && len(failed.Items) > 0:
		b.WriteString("These could not be restored. They may be missing, or have the right size but wrong content:\n\n")
		for i, item := range failed.Items {
			if i == failedListed {
				fmt.Fprintf(&b, "  and %d more\n", len(failed.Items)-i)
				break
			}
			fmt.Fprintf(&b, "  %s\n", filepath.Join(target, filepath.FromSlash(item)))
		}
		if failed.Ended && (kind == restic.Damaged || kind == restic.Unknown) { // it went on with the others
			fmt.Fprintf(&b, "\nThe other files are in %s.", target)
		} else {
			fmt.Fprintf(&b, "\nOther files are in %s, but some may be missing or cut short.", target)
		}
	case kind == restic.Damaged:
		fmt.Fprintf(&b, "Some files are in %s, but some of them may be damaged or missing, and Rootcellar cannot tell which.", target)
	default:
		fmt.Fprintf(&b, "Some files are in %s, but the restore did not get to its end, so others may be missing or cut short.", target)
	}
	fmt.Fprintf(&b, "\n\nUse another new folder for the next try. %s", advice)
	return strings.TrimSpace(b.String())
}

const latest = "latest"

// severalComputers is why "latest" says too little.
type severalComputers struct {
	newest []restic.Snapshot // one of each
}

func (e *severalComputers) Error() string {
	return "more than one computer has backups of this, so \"latest\" does not tell which one is meant"
}

// source is where something may be restored from.
type source struct {
	snapshot restic.Snapshot
	item     string // its path as in a listing
}

// findSources returns the snapshots that may hold the file or folder that the user
// means, the best one first. id is an ID, a part of one from its start, or latest,
// which is the newest snapshot of each folder that the path is in. The error is a
// *severalComputers if latest could be from more than one, as a replacement may have
// backed up a folder that was still empty.
func findSources(all []restic.Snapshot, id, given string, now time.Time) ([]source, error) {
	var found []source
	if id == latest {
		seen := map[string]bool{}
		// One from the future was made while the clock was wrong, so it goes last.
		newestFirst := slices.Clone(all)
		slices.Reverse(newestFirst)
		slices.SortStableFunc(newestFirst, func(a, b restic.Snapshot) int {
			return after(a.Time, now) - after(b.Time, now)
		})
		var ofEach []restic.Snapshot // computer, the newest one
		for _, s := range newestFirst {
			for _, folder := range s.Paths {
				item, ok := itemIn(folder, given)
				if !ok {
					continue
				}
				if !slices.ContainsFunc(ofEach, func(other restic.Snapshot) bool { return other.Machine == s.Machine }) {
					ofEach = append(ofEach, s)
				}
				if !seen[folder] {
					seen[folder] = true
					found = append(found, source{s, item})
				}
			}
		}
		if len(ofEach) > 1 {
			return nil, &severalComputers{ofEach}
		}
		if len(found) == 0 {
			return nil, fmt.Errorf("%s is not in a folder with backups. There are backups of:\n%s", given, folderList(all))
		}
		return found, nil
	}

	var matches []restic.Snapshot
	for _, s := range all {
		if id != "" && strings.HasPrefix(s.ID, strings.ToLower(id)) {
			matches = append(matches, s)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf(`there is no snapshot %q. "rootcellar snapshots" lists them`, id)
	case 1:
	default:
		return nil, fmt.Errorf("%d snapshots begin with %q, so more of the ID is needed", len(matches), id)
	}
	for _, folder := range matches[0].Paths {
		if item, ok := itemIn(folder, given); ok {
			found = append(found, source{matches[0], item})
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("%s is not in the snapshot %s, which is of:\n%s", given, id, folderList(matches))
	}
	return found, nil
}

func after(t, now time.Time) int {
	if t.After(now) {
		return 1
	}
	return 0
}

// stored returns the path of the item with the letter case that it has in the
// snapshot, or "".
func stored(ctx context.Context, repo *restic.Repo, src source) string {
	nodes, err := repo.List(ctx, src.snapshot.ID)
	if err != nil {
		return ""
	}
	i := slices.IndexFunc(nodes, func(n restic.Node) bool { return strings.EqualFold(n.Path, src.item) })
	if i < 0 {
		return ""
	}
	return nodes[i].Path
}

// itemIn returns the path in a listing of the file or folder that the user means, if
// it is folder, from Snapshot.Paths, or is in it.
func itemIn(folder, given string) (item string, ok bool) {
	base := itemPath(folder)
	bases := []string{base}
	if filepath.IsAbs(folder) {
		// The folder may be below a link that the user did not write.
		bases = append(bases, itemPath(paths.Resolve(folder)))
	}
	for _, candidate := range itemPaths(given) {
		for _, b := range bases {
			if rest, ok := below(b, candidate); ok {
				return path.Join(base, rest), true
			}
		}
	}
	return "", false
}

// below returns the rest of item after folder, both as in a listing.
func below(folder, item string) (rest string, ok bool) {
	folder = strings.TrimSuffix(folder, "/") + "/"
	item += "/"
	if len(item) < len(folder) || !paths.Same(item[:len(folder)], folder) {
		return "", false
	}
	return item[len(folder):], true
}

// itemPaths returns what a path from the user may be in a listing.
func itemPaths(given string) []string {
	if drivePath.MatchString(given) && !filepath.IsAbs(given) {
		return []string{itemPath(given)} // from a Windows computer that this one replaces
	}
	var all []string
	if strings.HasPrefix(given, "/") {
		all = append(all, path.Clean(given))
	}
	local := fullPath(given)
	// The last name is kept if it is a link, as the backup has the link itself.
	return append(all, itemPath(local), itemPath(filepath.Join(paths.Resolve(filepath.Dir(local)), filepath.Base(local))),
		itemPath(paths.Resolve(local)))
}

// expandHome replaces a leading ~ in a path from the user, as not every shell does. It
// means the same folder as in the configuration.
func (c *call) expandHome(given string) (string, error) {
	if !strings.HasPrefix(given, "~") {
		return given, nil
	}
	home, err := c.dir.Home()
	if err != nil || given == "~" {
		return home, err
	}
	return config.ExpandHome(given, home), nil
}

// localPath returns the full path that the user means.
func (c *call) localPath(given string) (string, error) {
	local, err := c.expandHome(given)
	if err != nil {
		return "", err
	}
	return filepath.Abs(local)
}

// fullPath is filepath.Abs, or the path as it is if that fails.
func fullPath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

var drivePath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

// itemPath returns the path in a listing of a full path, which may be from Windows
// also when this computer is not.
func itemPath(full string) string {
	if drivePath.MatchString(full) && !filepath.IsAbs(full) {
		return path.Clean("/" + full[:1] + "/" + strings.ReplaceAll(full[3:], `\`, "/"))
	}
	return restic.ItemPath(full)
}
