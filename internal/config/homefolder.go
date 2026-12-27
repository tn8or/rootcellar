// SPDX-License-Identifier: MPL-2.0

package config

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"time"

	"go.yaml.in/yaml/v3"
)

// ForHomeFolder returns the configuration in b with the whole home folder and the rules
// in exclude instead of its own folders and rules. The home folder is backed up as often
// as the most frequent of the folders.
//
// b may be from another system: its paths are not read, but its target must be a server.
// The settings for retention and mail are copied, and it is left to Parse to check them.
func ForHomeFolder(b []byte, exclude []string) ([]byte, error) {
	f, err := decode(b)
	if err != nil {
		return nil, err
	}
	if f.Target != "" && !isURL(f.Target) {
		return nil, errors.New("target: the backups must go to a server, as in sftp://user@host/path, because a folder on one system cannot be used on the other")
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
	f.Folders, f.Exclude = []folder{home}, exclude

	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(f), enc.Close()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
