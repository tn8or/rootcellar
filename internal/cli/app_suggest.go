// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
)

// A newer version can suggest more exclude rules than the one that a setup was made with. The
// window asks once about each of them. What the person has decided about is in a file of its
// own, and not in the configuration: to say no must not start the background job again.

// suggestedRules returns all suggested rules for this system.
func suggestedRules() (all []string) {
	for _, g := range config.Suggestions(systemName) {
		all = append(all, g.Rules...)
	}
	return all
}

// offered returns the suggested rules that the person has decided about: those that were kept as
// such, and those in the configuration text, also if they are removed from it later.
func (c *call) offered(text []byte) []string {
	all := c.readOffered()
	home, err := c.dir.Home()
	if err != nil {
		return all
	}
	written, err := config.ReadWritten(text)
	if err != nil {
		return all
	}
	var there []string
	for _, rule := range written.Exclude {
		there = append(there, config.ExpandHome(rule, home))
	}
	for _, rule := range suggestedRules() {
		if slices.Contains(there, config.ExpandHome(rule, home)) && !slices.Contains(all, rule) {
			all = append(all, rule)
		}
	}
	return all
}

// readOffered returns nothing for a file that is damaged, as it is only asked once more then.
func (c *call) readOffered() (rules []string) {
	text, err := atomicfile.Read(c.dir.Offered())
	if err == nil {
		err = json.Unmarshal(text, &rules)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("it is not known which exclude rules were suggested before", "error", err)
		return nil
	}
	return rules
}

// keepOffered saves what offered returns from now on, if it is not saved already.
func (c *call) keepOffered(rules []string) error {
	old := c.readOffered()
	if !slices.ContainsFunc(rules, func(rule string) bool { return !slices.Contains(old, rule) }) {
		return nil
	}
	rules = slices.Compact(slices.Sorted(slices.Values(slices.Concat(old, rules))))
	text, err := json.MarshalIndent(rules, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(c.dir.Offered(), append(text, '\n'), atomicfile.UserAndAdministrators)
}

// Suggestions returns the suggested exclude rules that are not in the configuration, and that the
// person has not decided about. Those that change nothing for the folders are not among them.
// They are asked about when they do.
func (a *App) Suggestions(ctx context.Context) (_ []config.SuggestionGroup, err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return nil, Explain(err)
	}
	text, home, cfg, err := c.settings()
	if err != nil {
		return nil, err
	}
	offered := c.offered(text)
	if err := c.keepOffered(offered); err != nil {
		slog.Warn("it is not saved which exclude rules were suggested", "error", err)
	}
	groups := []config.SuggestionGroup{}
	for _, g := range config.Suggestions(systemName) {
		g.Rules = slices.DeleteFunc(g.Rules, func(rule string) bool {
			return slices.Contains(offered, rule) || !changes(cfg, config.ExpandHome(rule, home))
		})
		if len(g.Rules) > 0 {
			groups = append(groups, g)
		}
	}
	return groups, nil
}

// changes tells whether a rule could leave out more than cfg does, but not all of a folder. It
// goes by the names alone, as a disk may not answer.
func changes(cfg *config.Config, rule string) bool {
	place := rule // what is above the first pattern
	for strings.ContainsAny(place, patternSigns) && filepath.Dir(place) != place {
		place = filepath.Dir(place)
	}
	more := false
	for _, f := range cfg.Folders {
		if restic.LeavesOutAll(rule, f.Path) {
			return false
		}
		rules := cfg.ExcludesFor(f)
		if slices.Contains(rules, rule) {
			continue
		}
		if filepath.IsAbs(rule) {
			_, inside := paths.Rel(f.Path, place)
			_, around := paths.Rel(place, f.Path)
			if !inside && !around || slices.ContainsFunc(rules, func(r string) bool { return restic.LeavesOutAll(r, place) }) {
				continue
			}
		}
		more = true
	}
	return more
}

// SaveSuggestions adds the rules in add to the configuration, and keeps in mind that the person
// has decided about all in shown. Both have rules from Suggestions.
func (a *App) SaveSuggestions(ctx context.Context, add, shown []string) (err error) {
	defer a.shown(&err)
	known := suggestedRules()
	for _, rule := range slices.Concat(add, shown) {
		if !slices.Contains(known, rule) {
			return &AppError{"bad-rule", "This is not a rule that Rootcellar suggests: " + rule, ""}
		}
	}
	c, err := a.call(ctx)
	if err != nil {
		return Explain(err)
	}
	text, _, _, err := c.settings()
	if err != nil {
		return err
	}
	// Somebody may have added some of them since.
	there := c.offered(text)
	written, err := config.ReadWritten(text)
	if err != nil {
		return Explain(err)
	}
	add = slices.DeleteFunc(slices.Clone(add), func(rule string) bool { return slices.Contains(written.Exclude, rule) })
	if len(add) > 0 {
		if err := a.SaveFolders(ctx, config.Change{Exclude: config.Rules{Add: add}}, versionOf(text)); err != nil {
			return err
		}
	}
	if err := c.keepOffered(slices.Concat(there, shown)); err != nil {
		if len(add) > 0 { // which is what matters, and the others are asked about once more
			slog.Warn("it is not saved which exclude rules were suggested", "error", err)
			return nil
		}
		return &AppError{"other", "Your answer could not be saved: " + err.Error(), "Check that you are logged in as the person who made the setup, and that the disk is not full."}
	}
	return nil
}
