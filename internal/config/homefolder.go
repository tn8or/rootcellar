// SPDX-License-Identifier: MPL-2.0

package config

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/tn8or/rootcellar/internal/paths"
)

// ForHomeFolder returns the configuration in b with the whole home folder and the rules
// from SuggestedExcludes for system instead of its own folders and rules. The home folder is backed up as often
// as the most frequent of the folders.
//
// b may be from another system: its paths are not read, but its target must be a server.
// The settings for retention and mail are copied, and it is left to Parse to check them.
func ForHomeFolder(b []byte, system string) ([]byte, error) {
	f, err := decode(b)
	if err != nil {
		return nil, err
	}
	if f.Target != "" && !isURL(f.Target) {
		return nil, errors.New("target: the backups must go to a server or a bucket, as in sftp://user@host/path or s3:https://host/bucket/path, because a folder on one system cannot be used on the other")
	}
	if _, err := parseTarget(f.Target, ""); err != nil {
		return nil, fmt.Errorf("target: %w", err)
	}

	home := folder{Path: yaml.Node{Kind: yaml.ScalarNode, Value: "~"}}
	shortest := time.Duration(math.MaxInt64)
	for i, in := range f.Folders {
		every, err := parseDuration(in.Every, defaultEvery)
		if err != nil {
			return nil, fmt.Errorf("folders[%d].every: %w", i, err)
		}
		if every < shortest {
			shortest, home.Every = every, in.Every
		}
	}
	// These are written below, with comments.
	cloud, threads := f.CloudFiles, defaultThreads
	if f.Threads != nil {
		threads = *f.Threads
	}
	connections := defaultConnections
	if f.Connections != nil {
		connections = *f.Connections
	}
	awake, onBattery := f.KeepAwake == nil || *f.KeepAwake, f.onBattery()
	history := -1
	if f.History != nil {
		history = *f.History
	}
	f.CloudFree = "" // which is about the disk of the other computer
	f.Photos = nil   // each system has its own library
	f.Folders, f.Exclude, f.CloudFiles, f.Threads, f.Connections, f.KeepAwake, f.OnBattery, f.History = []folder{home}, nil, false, nil, nil, nil, nil, nil

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(f), enc.Close()); err != nil {
		return nil, err
	}
	out.WriteString("\n" + CloudFilesSetting(cloud) + "\n" + ThreadsSetting(threads) + "\n" + ConnectionsSetting(connections) + "\n" + KeepAwakeSetting(awake) + "\n" + OnBatterySetting(onBattery) + "\n" + HistorySetting(history) + "\n" + SuggestedExcludes(system))
	return out.Bytes(), nil
}

// PathWithoutTilde is a path that is in the home folder, but not written with ~.
type PathWithoutTilde struct {
	Line   int    // in the text
	Better string // how to write it
}

// PathsWithoutTilde returns the paths in b that only fit a computer where the home
// folder has the same name: the target, the folders and the exclude rules.
func PathsWithoutTilde(b []byte, home string) ([]PathWithoutTilde, error) {
	var text struct {
		Target  yaml.Node
		Exclude []yaml.Node
		Folders []struct {
			Path    yaml.Node
			Exclude []yaml.Node
		}
	}
	if err := yaml.Unmarshal(b, &text); err != nil {
		return nil, err
	}
	nodes := append([]yaml.Node{text.Target}, text.Exclude...)
	for _, f := range text.Folders {
		nodes = append(append(nodes, f.Path), f.Exclude...)
	}
	var found []PathWithoutTilde
	for _, n := range nodes {
		path, err := folderPath(n)
		if err != nil {
			return nil, err
		}
		if below, ok := belowHome(path, home); ok {
			found = append(found, PathWithoutTilde{n.Line, "~/" + filepath.ToSlash(below)})
		}
	}
	return found, nil
}

// WithTilde returns how to write a full path in a configuration: with ~ if it is in home.
func WithTilde(path, home string) string {
	switch below, ok := belowHome(path, home); {
	case !ok:
		return path
	case below == "":
		return "~"
	default:
		return "~/" + filepath.ToSlash(below)
	}
}

// belowHome returns the path from home to a full path or rule, if it is in home. The
// path to home itself is "".
func belowHome(path, home string) (below string, ok bool) {
	if !filepath.IsAbs(path) {
		return "", false
	}
	below, ok = paths.Rel(home, path)
	if !ok {
		below, ok = paths.Rel(paths.Resolve(home), paths.Resolve(path))
	}
	if below == "." {
		below = ""
	}
	return below, ok
}
