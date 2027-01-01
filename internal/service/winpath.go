// SPDX-License-Identifier: MPL-2.0

package service

import (
	"errors"
	"slices"
	"strings"
)

// maxPath is how long a PATH we write, as cmd does not read a longer line.
const maxPath = 8191

var errPathFull = errors.New("the PATH of this computer has no room for more")

// withFolder returns the value of PATH with folder at its end. It is the same if the folder
// is there already. Nothing else in it changes, as it may not be ours to put right.
func withFolder(value, folder string) (string, error) {
	for _, entry := range strings.Split(value, ";") {
		entry = strings.Trim(strings.TrimSpace(entry), `"`)
		if strings.EqualFold(strings.TrimRight(entry, `\`), folder) {
			return value, nil
		}
	}
	if value != "" {
		value += ";"
	}
	if value += folder; len(value) > maxPath {
		return "", errPathFull
	}
	return value, nil
}

// withoutFolder returns the value of PATH without what withFolder has added.
func withoutFolder(value, folder string) string {
	entries := strings.Split(value, ";")
	for n, entry := range slices.Backward(entries) {
		if strings.EqualFold(entry, folder) {
			return strings.Join(slices.Delete(entries, n, n+1), ";")
		}
	}
	return value
}
