// SPDX-License-Identifier: MPL-2.0

// Package access finds out whether macOS lets this program read all files. Some folders
// can only be read with Full Disk Access, which a person must turn on.
package access

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/paths"
)

// Probes are the folders that tell, below the home folder. There are none on other systems.
// Tests use folders of their own.
var Probes = probes

// Refused returns a probe that this program may not read, if one is to be backed up. One
// that is not there tells nothing.
func Refused(cfg *config.Config) (path string, refused bool) {
	if len(Probes) == 0 {
		return "", false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	for _, name := range Probes {
		probe := filepath.Join(home, name)
		if backedUp(cfg, probe) && closed(probe) {
			return probe, true
		}
	}
	return "", false
}

// closed tells whether the system refuses to list a folder.
func closed(folder string) bool {
	f, err := os.Open(folder)
	if err == nil {
		defer f.Close()
		_, err = f.Readdirnames(1)
	}
	return errors.Is(err, fs.ErrPermission) // both "operation not permitted" and "permission denied"
}

// backedUp tells whether probe is in one of the folders. Of the exclude rules, it only
// understands those that are the full path of probe or of a folder above it.
func backedUp(cfg *config.Config, probe string) bool {
	return slices.ContainsFunc(cfg.Folders, func(f config.Folder) bool {
		_, inside := paths.Rel(paths.Resolve(f.Path), paths.Resolve(probe))
		return inside && !slices.ContainsFunc(cfg.ExcludesFor(f), func(rule string) bool {
			_, out := paths.Rel(rule, probe)
			return out && filepath.IsAbs(rule)
		})
	})
}
