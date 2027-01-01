// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
)

// FolderSettings is what is backed up and what is left out, as it is in the configuration.
type FolderSettings struct {
	Version     string          `json:"version"` // of the text of the file, for SaveFolders
	File        string          `json:"file"`
	Folders     []FolderSetting `json:"folders"`
	Rules       []Rule          `json:"rules"`       // for all folders
	Cloud       string          `json:"cloud"`       // "on" or "off"; "" where restic does not know files in the cloud
	KeepAllDays int             `json:"keepAllDays"` // these two as in config.Retention
	KeepMonthly int             `json:"keepMonthly"`
	OwnFiles    string          `json:"ownFiles"` // the folder that is always left out
}

// FolderSetting is one folder that is backed up.
type FolderSetting struct {
	Path      string `json:"path"`      // as it is written, which is its name for a change
	Full      string `json:"full"`      // where that is
	Every     string `json:"every"`     // "1h", "4h", "24h" or "7d" if it is one of these, or as it is written
	EveryText string `json:"everyText"` // the same in words, such as "36 hours"
	Rules     []Rule `json:"rules"`     // for this folder only
	Missing   bool   `json:"missing"`   // it is not on this computer
}

// Rule is an exclude rule.
type Rule struct {
	Rule  string `json:"rule"`  // as it is written
	About string `json:"about"` // what it is for, if it is a suggested one
}

// PickedFolder is a folder that could be backed up.
type PickedFolder struct {
	Path  string   `json:"path"` // how to write it
	Full  string   `json:"full"`
	Notes []string `json:"notes"` // what the person should know before they add it
}

var systemName = runtime.GOOS

// everyChoices are what the window offers.
var everyChoices = map[time.Duration]string{time.Hour: "1h", 4 * time.Hour: "4h", 24 * time.Hour: "24h", 7 * 24 * time.Hour: "7d"}

// everyInWords returns an interval as FolderSetting has it. Nothing is rounded.
func everyInWords(written string, every time.Duration) (value, text string) {
	value = written
	if choice, ok := everyChoices[every]; ok {
		value = choice
	}
	switch {
	case every%(24*time.Hour) == 0 && every > 24*time.Hour:
		return value, count(int(every/(24*time.Hour)), "day")
	case every%time.Hour == 0:
		return value, count(int(every/time.Hour), "hour")
	case every%time.Minute == 0:
		return value, count(int(every/time.Minute), "minute")
	}
	return value, every.String()
}

func versionOf(text []byte) string {
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// settings reads the configuration, and what ~ means in it.
func (c *call) settings() (text []byte, home string, cfg *config.Config, err error) {
	text, err = atomicfile.Read(c.dir.Config())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", nil, &AppError{"not-set-up", "Rootcellar is not set up on this computer.", ""}
	}
	if err == nil {
		home, err = c.dir.Home()
	}
	if err != nil {
		return nil, "", nil, &AppError{"refused", sentence(err.Error()) + ".", "Check that you are logged in as the person who made the setup, and that the files of Rootcellar can be read."}
	}
	if cfg, err = config.Parse(text, home); err != nil {
		return nil, "", nil, &AppError{"settings", "The settings cannot be used: " + err.Error(), "Correct the file " + c.dir.Config() + "."}
	}
	return text, home, cfg, nil
}

func rulesOf(home string, written []string) []Rule {
	rules := []Rule{}
	for _, rule := range written {
		r := Rule{rule, config.AboutRule(systemName, home, rule)}
		if !slices.Contains(rules, r) {
			rules = append(rules, r)
		}
	}
	return rules
}

// Folders returns what is backed up and left out.
func (a *App) Folders(ctx context.Context) (FolderSettings, error) {
	c, err := a.call(ctx)
	if err != nil {
		return FolderSettings{}, Explain(err)
	}
	text, home, cfg, err := c.settings()
	if err != nil {
		return FolderSettings{}, err
	}
	written, err := config.ReadWritten(text)
	if err != nil {
		return FolderSettings{}, Explain(err)
	}
	out := FolderSettings{Version: versionOf(text), File: c.dir.Config(), Folders: []FolderSetting{}, Rules: rulesOf(home, written.Exclude),
		KeepAllDays: cfg.Retention.KeepAllDays, KeepMonthly: cfg.Retention.KeepMonthly, OwnFiles: string(c.dir)}
	if restic.KnowsCloudFiles {
		out.Cloud = map[bool]string{true: "on", false: "off"}[cfg.CloudFiles]
	}
	looks := c.lookAt(cfg.Folders)
	for i, f := range cfg.Folders { // in the same order
		value, words := everyInWords(written.Folders[i].Every, f.Every)
		out.Folders = append(out.Folders, FolderSetting{Path: written.Folders[i].Path, Full: f.Path, Every: value, EveryText: words,
			Rules: rulesOf(home, written.Folders[i].Exclude), Missing: looks[f.Path].missing})
	}
	return out, nil
}

const nothingSaved = "Nothing was saved."

// SaveFolders puts a change in the configuration, if that still has the version that Folders
// returned. What the commands would refuse is refused with the same text. Rootcellar uses the
// change when it is started again; see UseSettings.
func (a *App) SaveFolders(ctx context.Context, change config.Change, version string) error {
	c, err := a.call(ctx)
	if err != nil {
		return Explain(err)
	}
	// Another command may be about to write the same file, or to start from it.
	if holder, held := c.dir.Holder(); held && holder.Command != "run" {
		return busyWith(holder.Command)
	}
	text, home, before, err := c.settings()
	if err != nil {
		return err
	}
	changed := &AppError{"changed", "The settings were changed somewhere else after this page was opened. " + nothingSaved, "Open the page again to see them as they are now, and make your change once more."}
	if versionOf(text) != version {
		return changed
	}
	edited, err := config.Edit(text, change)
	byHand := (*config.ByHandError)(nil)
	switch {
	case errors.Is(err, config.ErrNoSuchFolder):
		return changed
	case errors.As(err, &byHand):
		where := ""
		if byHand.Line > 0 {
			where = fmt.Sprintf(" It is about line %d.", byHand.Line)
		}
		return &AppError{"by-hand", "The settings are written in a way that this window cannot change without harm to the rest. " + nothingSaved,
			"Change them in a text editor, in " + c.dir.Config() + "." + where}
	case err != nil:
		return refused(err)
	}
	if bytes.Equal(edited, text) {
		return nil
	}
	after, err := config.Parse(edited, home)
	if err != nil {
		return refused(err)
	}
	if err := c.checkFolders(after, home, newFolders(before, after)); err != nil {
		return err
	}
	if err := leavesOutAll(before, after); err != nil {
		return &AppError{"refused", err.Error() + " " + nothingSaved, "Change the rule, or the folder."}
	}
	// It took a while to look at the folders.
	if now, err := atomicfile.Read(c.dir.Config()); err != nil || !bytes.Equal(now, text) {
		return changed
	}
	if err := atomicfile.Replace(c.dir.Config(), edited); err != nil {
		return &AppError{"other", "The settings could not be saved: " + err.Error(), "Check that you are logged in as the person who made the setup, and that the disk is not full."}
	}
	return nil
}

// placeInFile is where a fault is in the file, which says nothing in a window.
var placeInFile = regexp.MustCompile(`^(folders(\[\d+\])?(\.\w+)?|exclude|target): `)

// refused is for what the commands refuse too.
func refused(err error) *AppError {
	text := sentence(placeInFile.ReplaceAllString(err.Error(), ""))
	if !strings.Contains(text, "Nothing was changed") {
		text += ". " + nothingSaved
	} else {
		text += "."
	}
	return &AppError{"refused", text, ""}
}

// newFolders returns the folders that are only in after.
func newFolders(before, after *config.Config) []string {
	old := folderPaths(before.Folders)
	return slices.DeleteFunc(folderPaths(after.Folders), func(path string) bool { return slices.Contains(old, path) })
}

// checkFolders looks at the folders as the commands do before they use them. Only what is added
// must be on a drive that the background job sees, as a disk may just not be connected.
func (c *call) checkFolders(cfg *config.Config, home string, added []string) error {
	if err := cfg.CheckOverlap(); err != nil {
		return refused(err)
	}
	own := *cfg
	own.Folders = slices.Clone(cfg.Folders) // as newSession adds rules
	for i := range own.Folders {
		own.Folders[i].Exclude = slices.Clone(own.Folders[i].Exclude)
	}
	s, err := c.newSession(&own, home)
	if err != nil {
		return refused(err)
	}
	person, _ := c.dir.Person() // if it is not known, the drives of whoever asks count
	if err := s.checkPlaces(added, person.ID); err != nil {
		return refused(err)
	}
	return nil
}

// leavesOutAll finds a rule that leaves out all of a folder, as its backups would fail. before
// has what is not the fault of a change; it may be nil.
func leavesOutAll(before, after *config.Config) error {
	type pair struct{ rule, folder string }
	pairs := func(cfg *config.Config) (all []pair) {
		for _, f := range cfg.Folders {
			stored, err := restic.Resolve(f.Path)
			if err != nil {
				stored = f.Path
			}
			for _, rule := range cfg.ExcludesFor(f) {
				if restic.LeavesOutAll(rule, stored) {
					all = append(all, pair{rule, f.Path})
				}
			}
		}
		return all
	}
	var old []pair
	if before != nil {
		old = pairs(before)
	}
	for _, p := range pairs(after) {
		if !slices.Contains(old, p) {
			return fmt.Errorf(`The rule "%s" leaves out all of %s, so nothing in it would be backed up.`, p.rule, p.folder) //nolint:staticcheck // It is for the window.
		}
	}
	return nil
}

// UseSettings starts the background job again, so that it uses the settings that were saved.
// It returns "used", "waits" if Rootcellar does not run, and uses them when it does, or "window"
// if a person must start it again, as it runs in a window.
func (a *App) UseSettings(ctx context.Context) (string, error) {
	c, err := a.call(context.WithoutCancel(ctx))
	if err != nil {
		return "", Explain(err)
	}
	unused := func(err error) *AppError {
		return &AppError{"not-used", "Your changes are saved, but not used yet: " + err.Error(), "Go back to the first page, which shows how Rootcellar runs and what you can do."}
	}
	s, err := c.loadSetUp()
	if err != nil {
		return "", unused(err)
	}
	holder, held := c.dir.Holder()
	runs := held && holder.Command == "run"
	if runs && holder.Config == s.version {
		return "used", nil
	} else if runs && !holder.Hosted {
		return "window", nil
	}
	job, other, err := c.job()
	switch {
	case err != nil:
		return "", unused(err)
	case !job.Installed || other != "" || !job.Running && !runs:
		return "waits", nil
	case held && !runs:
		return "", unused(busyWith(holder.Command))
	}
	defer a.forgetJob()

	// A backup that is due is tried again by itself. One that was only asked for is not.
	again := ""
	b := background{running: runs, held: held, holder: holder}
	for _, f := range s.cfg.Folders {
		if st := s.state.Folders[f.Path]; b.backsUp(st) && engine.NextBackup(f, st, a.now()).After(a.now()) {
			again = f.Path
		}
	}
	if err := c.Service.Stop(c.ctx); err != nil {
		return "", unused(c.startAgain(!c.runsNow(), err)) // it may have stopped all the same
	}
	notStarted := func(why, do string) *AppError {
		return &AppError{"not-started", "Your changes are saved, but Rootcellar did not start again" + why + ". No backups are made until this is solved.", do}
	}
	if err := c.Service.Start(c.ctx); err != nil {
		return "", notStarted(": "+err.Error(), "Go back to the first page and press Start.")
	}
	if _, runs := c.started(s.version, func(j datadir.HeldError) bool { return j.Command == "run" }); !runs {
		return "", notStarted(" within "+duration(startTimeout), "This file may tell why: "+c.logOf(job))
	}
	if again != "" {
		if err := c.dir.RequestBackup(again); err != nil {
			return "", &AppError{"not-resumed", "Your changes are used, but the backup that was stopped does not go on by itself before it is due: " + err.Error(), "Press Back up now on the first page."}
		}
	}
	return "used", nil
}

// runsNow tells whether a copy of the program runs.
func (c *call) runsNow() bool {
	holder, held := c.dir.Holder()
	return held && holder.Command == "run"
}

// fullPaths returns folders as they are written as full paths.
func fullPaths(home string, written []string) []string {
	all := make([]string, len(written))
	for i, path := range written {
		all[i] = filepath.Clean(config.ExpandHome(path, home))
		if path == "~" {
			all[i] = home
		}
	}
	return all
}

// NewFolder looks at a folder that the person has chosen, before it is added. there has the
// folders on the page, as they are written.
func (a *App) NewFolder(ctx context.Context, path string, there []string) (PickedFolder, error) {
	c, err := a.call(ctx)
	if err != nil {
		return PickedFolder{}, Explain(err)
	}
	_, home, cfg, err := c.settings()
	if err != nil {
		return PickedFolder{}, err
	}
	if !utf8.ValidString(path) || !filepath.IsAbs(path) {
		return PickedFolder{}, &AppError{"refused", "The name of this folder cannot be written in the settings.", "Give the folder another name, or choose the one that it is in."}
	}
	path = filepath.Clean(path)
	p := PickedFolder{Path: config.WithTilde(path, home), Full: path, Notes: []string{}}
	real := paths.Resolve(path)
	for i, full := range fullPaths(home, there) {
		other := paths.Resolve(full)
		_, within := paths.Rel(other, real)
		_, around := paths.Rel(real, other)
		switch {
		case within && around:
			return PickedFolder{}, &AppError{"there", fmt.Sprintf(`"%s" is on the list already.`, there[i]), ""}
		case within:
			p.Notes = append(p.Notes, fmt.Sprintf(`It is in "%s", which is backed up already. You only need it here too if it should be backed up more often, or with other rules.`, there[i]))
		case around:
			p.Notes = append(p.Notes, fmt.Sprintf(`"%s" is in it, so that is backed up with both. You can remove "%[1]s", unless it should be backed up more often.`, there[i]))
		}
	}
	cfg.Folders = []config.Folder{{Path: path, Every: 24 * time.Hour}}
	if err := c.checkFolders(cfg, home, []string{path}); err != nil {
		return PickedFolder{}, err
	}
	if isShare(path) {
		p.Notes = append(p.Notes, "It is on the network. Rootcellar opens it as this computer, and not as you. Some servers refuse that, and then the first page tells it.")
	}
	return p, nil
}

// NewRule looks at a rule that the person has typed. folders has those that it is for, as they
// are written.
func (a *App) NewRule(ctx context.Context, rule string, folders []string) (Rule, error) {
	return a.newRule(ctx, folders, func(string) (string, error) { return strings.TrimSpace(rule), nil })
}

// RuleForPath returns the rule that leaves out a file or folder. folders are as for NewRule.
func (a *App) RuleForPath(ctx context.Context, path string, folders []string) (Rule, error) {
	return a.newRule(ctx, folders, func(home string) (string, error) {
		if !utf8.ValidString(path) || !filepath.IsAbs(path) {
			return "", &AppError{"bad-rule", "The name cannot be written in the settings.", "Leave out the folder that it is in."}
		}
		path = filepath.Clean(path)
		real := paths.Resolve(path)
		if !slices.ContainsFunc(fullPaths(home, folders), func(folder string) bool {
			_, within := paths.Rel(paths.Resolve(folder), real)
			_, around := paths.Rel(real, paths.Resolve(folder))
			return within || around
		}) {
			return "", &AppError{"outside", fmt.Sprintf(`"%s" is not in what this is about, so it is not backed up by that anyway.`, config.WithTilde(path, home)), ""}
		}
		written := config.WithTilde(path, home)
		if below, ok := strings.CutPrefix(written, "~/"); ok {
			return "~/" + restic.EscapePattern(below), nil
		}
		return restic.EscapePattern(path), nil // also for the home folder, as ~ is a name in a rule
	})
}

func (a *App) newRule(ctx context.Context, folders []string, write func(home string) (string, error)) (Rule, error) {
	c, err := a.call(ctx)
	if err != nil {
		return Rule{}, Explain(err)
	}
	_, home, _, err := c.settings()
	if err != nil {
		return Rule{}, err
	}
	rule, err := write(home)
	if err != nil {
		return Rule{}, err
	}
	if rule == "" {
		return Rule{}, &AppError{"bad-rule", "No rule was typed.", ""}
	}
	if err := config.CheckRule(rule); err != nil {
		return Rule{}, &AppError{"bad-rule", sentence(err.Error()) + ".", ""}
	}
	cfg := &config.Config{Exclude: []string{config.ExpandHome(rule, home)}}
	for _, path := range fullPaths(home, folders) {
		cfg.Folders = append(cfg.Folders, config.Folder{Path: path})
	}
	if err := leavesOutAll(nil, cfg); err != nil {
		return Rule{}, &AppError{"bad-rule", err.Error(), "To stop backing up a folder, remove it from the list."}
	}
	return Rule{rule, config.AboutRule(systemName, home, rule)}, nil
}
