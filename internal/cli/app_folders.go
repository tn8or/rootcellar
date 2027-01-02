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
	OnBattery   bool            `json:"onBattery"`   // whether backups are also made on battery
	Photos      string          `json:"photos"`      // whether the Photos library is backed up, "on" or "off"; "" where there is none
	PhotosSaved string          `json:"photosSaved"` // if it is on, how much of it is in the backup, or that this is not known
	// How many gigabytes are fetched at a time, must be free for more, and must be so at least.
	PhotosPortion   int `json:"photosPortion"`
	PhotosKeepFree  int `json:"photosKeepFree"`
	PhotosLeastFree int `json:"photosLeastFree"`

	Mail MailSettings `json:"mail"`

	KeepAllDays int    `json:"keepAllDays"` // these two as in config.Retention
	KeepMonthly int    `json:"keepMonthly"`
	OwnFiles    string `json:"ownFiles"` // the folder that is always left out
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
	Again string   `json:"again"` // the removed folder of the draft that it is, or ""
}

// Draft is what the person has on the page before it is saved. Folders and rules are as they
// are written.
type Draft struct {
	Folders []DraftFolder `json:"folders"`
	Rules   []string      `json:"rules"` // for all folders
}

// DraftFolder is a folder in a Draft.
type DraftFolder struct {
	Path    string   `json:"path"`
	Rules   []string `json:"rules"`
	Removed bool     `json:"removed"`
}

// Within tells if a folder is in another one of a Draft, and so backed up as a part of that.
type Within struct {
	Path    string `json:"path"`
	In      string `json:"in"`      // the folder around it that is still backed up, or ""
	LeftOut bool   `json:"leftOut"` // that leaves it out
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
func (a *App) Folders(ctx context.Context) (_ FolderSettings, err error) {
	defer a.shown(&err)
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
	out := FolderSettings{Version: versionOf(text), File: c.dir.Config(), Folders: []FolderSetting{}, Rules: rulesOf(home, written.Exclude), Mail: mailOf(cfg.Alert), OnBattery: cfg.OnBattery,
		KeepAllDays: cfg.Retention.KeepAllDays, KeepMonthly: cfg.Retention.KeepMonthly, OwnFiles: string(c.dir)}
	if restic.KnowsCloudFiles {
		out.Cloud = map[bool]string{true: "on", false: "off"}[cfg.CloudFiles]
	}
	if c.Photos != nil {
		out.Photos = map[bool]string{true: "on", false: "off"}[cfg.Photos != nil]
		if cfg.Photos != nil {
			out.PhotosSaved = c.photosSoFar()
		}
		sizes, err := config.PhotosSizesIn(text)
		if err != nil {
			return FolderSettings{}, Explain(err)
		}
		out.PhotosPortion, out.PhotosKeepFree, out.PhotosLeastFree = sizes.Portion, sizes.KeepFree, sizes.LeastKeepFree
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
func (a *App) SaveFolders(ctx context.Context, change config.Change, version string) (err error) {
	defer a.shown(&err)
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
	save := func(write func() error) error { return write() }
	if change.Mail != nil {
		m, err := c.checkMail(*change.Mail, before.Alert)
		if err != nil {
			return err
		}
		change.Mail, save = &m.change, m.save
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
			"Ask the person who helps you with Rootcellar, or change them in a text editor, in " + c.dir.Config() + "." + where}
	case err != nil:
		return refused(err)
	}
	if bytes.Equal(edited, text) {
		return save(func() error { return nil }) // the password for mail may be new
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
	return save(func() error {
		// It took a while to look at the folders.
		if now, err := atomicfile.Read(c.dir.Config()); err != nil || !bytes.Equal(now, text) {
			return changed
		}
		if err := atomicfile.Replace(c.dir.Config(), edited); err != nil {
			return &AppError{"other", "The settings could not be saved: " + err.Error(), "Check that you are logged in as the person who made the setup, and that the disk is not full."}
		}
		return nil
	})
}

// placeInFile is where a fault is in the file, which says nothing in a window.
var placeInFile = regexp.MustCompile(`^(folders(\[\d+\])?(\.\w+)?|exclude|target|photos(\.\w+)?|retention(\.\w+)?|alert(\.\w+)?): `)

// refused is for what the commands refuse too.
func refused(err error) *AppError {
	if drive := (*driveError)(nil); errors.As(err, &drive) {
		return &AppError{"refused", sentence(drive.what()) + ". " + nothingSaved, drive.inWindow()}
	}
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
			return leavesOut(p.rule, p.folder)
		}
	}
	return nil
}

func leavesOut(rule, folder string) error {
	return fmt.Errorf(`"%s" would exclude all of %s.`, rule, folder) //nolint:staticcheck // It is for the window.
}

// RunningBackup returns a name for the backup that runs now, which no other one gets, or "" if
// there is none.
func (a *App) RunningBackup(ctx context.Context) (_ string, err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return "", Explain(err)
	}
	holder, held := c.dir.Holder() // before the state, as for status
	s, err := c.loadSetUp()
	if err != nil {
		return "", Explain(err)
	}
	b := background{running: held && holder.Command == "run", held: held, holder: holder}
	path, _ := s.turns(b, a.now())
	if path == "" {
		return "", nil
	}
	return s.state.Folders[path].LastAttempt.Format(time.RFC3339Nano) + " " + path, nil
}

// UseSettings starts the background job again, so that it uses the settings that were saved.
// It returns "used", "waits" if Rootcellar does not run, and uses them when it does, "window"
// if a person must start it again, as it runs in a window, or "not-installed" if there is no
// job for this setup that would do it.
func (a *App) UseSettings(ctx context.Context) (_ string, err error) {
	defer a.shown(&err)
	c, err := a.call(context.WithoutCancel(ctx))
	if err != nil {
		return "", Explain(err)
	}
	unused := func(err error) *AppError {
		return &AppError{"not-used", "Your changes are saved, but not used yet: " + err.Error(), "Go back to the first page, which shows how Rootcellar runs and what you can do."}
	}
	s, err := c.loadSetUp()
	if errors.Is(err, errNotSetUp) { // the first setup is on its way
		return "not-installed", nil
	} else if err != nil {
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
	case !job.Installed || other != "":
		return "not-installed", nil
	case !job.Running && !runs:
		return "waits", nil
	case held && !runs:
		return "", unused(busyWith(holder.Command))
	}
	defer a.forgetJob()

	again := s.cutOff(holder, held, a.now())
	if err := c.Service.Stop(c.ctx); err != nil && c.runsNow() {
		return "", unused(err)
	} // or it has stopped all the same, and must be started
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

// around returns a folder that is not removed and holds the one at path, and whether it leaves
// that out. One that has it is preferred.
func (d Draft) around(home, path string) (in string, leftOut bool) {
	real := paths.Resolve(path)
	for _, f := range d.Folders {
		full := fullPaths(home, []string{f.Path})[0]
		stored, ok := storedIn(full, real)
		if f.Removed || !ok || paths.Same(paths.Resolve(full), real) {
			continue
		}
		rules := slices.Concat(d.Rules, f.Rules)
		if !slices.ContainsFunc(rules, func(rule string) bool { return restic.LeavesOutAll(config.ExpandHome(rule, home), stored) }) {
			return f.Path, false
		}
		if in == "" {
			in, leftOut = f.Path, true
		}
	}
	return in, leftOut
}

// storedIn returns the path under which restic stores what is at real, which has no links, in a
// backup of folder, and whether it is in that.
func storedIn(folder, real string) (string, bool) {
	rel, inside := paths.Rel(paths.Resolve(folder), real)
	if !inside {
		return "", false
	}
	stored, err := restic.Resolve(folder)
	if err != nil {
		stored = folder
	}
	return filepath.Join(stored, rel), true
}

// Within tells for each folder in the draft, also a removed one, if it is in another.
func (a *App) Within(ctx context.Context, draft Draft) (_ []Within, err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return nil, Explain(err)
	}
	home, err := c.dir.Home()
	if err != nil {
		return nil, Explain(err)
	}
	all := make([]Within, len(draft.Folders))
	for i, f := range draft.Folders {
		in, leftOut := draft.around(home, fullPaths(home, []string{f.Path})[0])
		all[i] = Within{f.Path, in, leftOut}
	}
	return all, nil
}

// NewFolder looks at a folder that the person has chosen, before it is added to the draft.
func (a *App) NewFolder(ctx context.Context, path string, draft Draft) (_ PickedFolder, err error) {
	defer a.shown(&err)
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
	for _, f := range draft.Folders {
		other := paths.Resolve(fullPaths(home, []string{f.Path})[0])
		switch _, around := paths.Rel(real, other); {
		case paths.Same(real, other) && f.Removed:
			p.Again = f.Path
			return p, nil
		case paths.Same(real, other):
			return PickedFolder{}, &AppError{"there", fmt.Sprintf(`"%s" is on the list already.`, f.Path), ""}
		case around && !f.Removed:
			p.Notes = append(p.Notes, fmt.Sprintf(`"%s" is in it, so that is backed up with both. You can remove "%[1]s", unless it should be backed up more often.`, f.Path))
		}
	}
	cfg.Folders = []config.Folder{{Path: path, Every: 24 * time.Hour}}
	cfg.Exclude = nil
	for _, rule := range draft.Rules {
		cfg.Exclude = append(cfg.Exclude, config.ExpandHome(rule, home))
	}
	if err := c.checkFolders(cfg, home, []string{path}); err != nil {
		return PickedFolder{}, err
	}
	if err := leavesOutAll(nil, cfg); err != nil {
		return PickedFolder{}, &AppError{"refused", err.Error(), "That is on the list of what is excluded everywhere. Remove it there first, or choose another folder."}
	}
	if isShare(path) {
		p.Notes = append(p.Notes, "It is on the network. Rootcellar opens it as this computer, and not as you. Some servers refuse that, and then the first page tells it.")
	}
	return p, nil
}

// NewRule looks at a rule that the person has typed. folders has those that it is for, as they
// are written. Mostly it returns that rule. But restic reads a folder that is a link where it
// leads to, so a full path through a link becomes one rule for each folder that has the place.
func (a *App) NewRule(ctx context.Context, rule string, folders []string) (_ []Rule, err error) {
	defer a.shown(&err)
	return a.newRules(ctx, folders, func(home string) ([]string, error) {
		rule := strings.TrimSpace(rule)
		if rule == "" {
			return nil, &AppError{"bad-rule", "Nothing was typed.", ""}
		}
		full := config.ExpandHome(rule, home)
		if !filepath.IsAbs(full) || config.CheckRule(rule) != nil {
			return []string{rule}, nil
		}
		// What is before the first name with a pattern is a place.
		above, rest := filepath.Dir(full), filepath.Base(full)
		for strings.ContainsAny(above, patternSigns) && filepath.Dir(above) != above {
			above, rest = filepath.Dir(above), filepath.Join(filepath.Base(above), rest)
		}
		var rules []string
		for _, folder := range fullPaths(home, folders) {
			if stored, ok := storedIn(folder, paths.Resolve(above)); ok {
				if p := pattern(stored, rest); paths.Same(p, full) {
					rules = append(rules, rule)
				} else {
					rules = append(rules, writeRule(p, home))
				}
			}
		}
		if len(rules) == 0 {
			rules = []string{rule}
		}
		return rules, nil
	})
}

// patternSigns are those that are not themselves in a rule.
var patternSigns = map[bool]string{true: `*?[`, false: `*?[\`}[runtime.GOOS == "windows"]

// pattern is the rule for what rest matches in a folder.
func pattern(folder, rest string) string { return filepath.Join(restic.EscapePattern(folder), rest) }

// writeRule writes a rule with a full path with ~ if it is in the home folder. Links are not
// followed, as restic does not do that in a rule.
func writeRule(rule, home string) string {
	if below, ok := paths.Rel(restic.EscapePattern(home), rule); ok && below != "." && home == restic.EscapePattern(home) {
		return "~/" + filepath.ToSlash(below)
	}
	return rule
}

// RuleForPath returns the rule that leaves out a file or folder, or more if it is in several
// folders that are read under different paths. folders are as for NewRule.
func (a *App) RuleForPath(ctx context.Context, path string, folders []string) (_ []Rule, err error) {
	defer a.shown(&err)
	return a.newRules(ctx, folders, func(home string) ([]string, error) {
		if !utf8.ValidString(path) || !filepath.IsAbs(path) {
			return nil, &AppError{"bad-rule", "The name cannot be written in the settings.", "Exclude the folder that it is in."}
		}
		path := filepath.Clean(path)
		// A link that is chosen is left out, and not what it leads to, unless only that is in a
		// folder.
		for _, real := range []string{filepath.Join(paths.Resolve(filepath.Dir(path)), filepath.Base(path)), paths.Resolve(path)} {
			var rules []string
			for _, folder := range fullPaths(home, folders) {
				if _, around := paths.Rel(real, paths.Resolve(folder)); around {
					return nil, &AppError{"bad-rule", leavesOut(config.WithTilde(path, home), folder).Error(), notAFolder}
				}
				stored, ok := storedIn(folder, real)
				if !ok || slices.ContainsFunc(rules, func(rule string) bool { return restic.LeavesOutAll(config.ExpandHome(rule, home), stored) }) {
					continue
				}
				rule := writeRule(restic.EscapePattern(stored), home)
				if !restic.LeavesOutAll(config.ExpandHome(rule, home), stored) {
					return nil, &AppError{"bad-rule", "The name cannot be written in the settings.", "Exclude the folder that it is in."}
				}
				rules = append(rules, rule)
			}
			if len(rules) > 0 {
				return rules, nil
			}
		}
		return nil, &AppError{"outside", fmt.Sprintf(`"%s" is not in what this is about, so it is not backed up by that anyway.`, config.WithTilde(path, home)), ""}
	})
}

const notAFolder = "To stop backing up a folder, remove it from the list of folders."

func (a *App) newRules(ctx context.Context, folders []string, write func(home string) ([]string, error)) ([]Rule, error) {
	c, err := a.call(ctx)
	if err != nil {
		return nil, Explain(err)
	}
	_, home, _, err := c.settings()
	if err != nil {
		return nil, err
	}
	written, err := write(home)
	if err != nil {
		return nil, err
	}
	cfg := &config.Config{}
	for _, rule := range written {
		if err := config.CheckRule(rule); err != nil {
			return nil, &AppError{"bad-rule", sentence(err.Error()) + ".", ""}
		}
		cfg.Exclude = append(cfg.Exclude, config.ExpandHome(rule, home))
	}
	for _, path := range fullPaths(home, folders) {
		cfg.Folders = append(cfg.Folders, config.Folder{Path: path})
	}
	if err := leavesOutAll(nil, cfg); err != nil {
		return nil, &AppError{"bad-rule", err.Error(), notAFolder}
	}
	return rulesOf(home, written), nil
}
