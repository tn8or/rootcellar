// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// suffixes has what is added to the name of a file, for each type of resource, so that
// those of one asset stand together. The files of a Live Photo only differ in extension.
var suffixes = map[string]string{
	"photo":                     "",
	"video":                     "",
	"audio":                     "",
	"pairedVideo":               "",
	"alternatePhoto":            "",
	"fullSizePhoto":             "_edited",
	"fullSizeVideo":             "_edited",
	"fullSizePairedVideo":       "_edited",
	"adjustmentData":            "_edits",
	"adjustmentBasePhoto":       "_edit-base",
	"adjustmentBaseVideo":       "_edit-base",
	"adjustmentBasePairedVideo": "_edit-base",
}

// isOriginal tells whether Photos never changes this resource. Edits are kept beside it.
func isOriginal(kind string) bool {
	suffix, known := suffixes[kind]
	return known && suffix == ""
}

const longestName = 100 // bytes of the original name, without the extension

// fileNames returns the paths for the resources of an asset, with slashes. They only depend
// on the arguments. base is the original that gives the name.
func fileNames(key string, created time.Time, resources []Resource) []string {
	sum := sha256.Sum256([]byte(key))
	short := hex.EncodeToString(sum[:4])
	folder := "no date"
	if y := created.UTC().Year(); !created.IsZero() && y > 1800 && y < 3000 {
		folder = created.UTC().Format("2006/01")
	}
	base := "photo"
	for _, r := range resources {
		if isOriginal(r.Type) && r.Type != "pairedVideo" {
			if name := clean(strings.TrimSuffix(r.Name, path.Ext(r.Name))); name != "" {
				base = name
			}
			break
		}
	}
	var names []string
	taken := map[string]bool{}
	for _, r := range resources {
		suffix, known := suffixes[r.Type]
		if !known {
			suffix = "_" + clean(r.Type)
		}
		ext := clean(strings.TrimPrefix(path.Ext(r.Name), "."))
		if ext != "" {
			ext = "." + ext
		}
		name := ""
		for n := 1; name == "" || taken[strings.ToLower(name)]; n++ {
			again := ""
			if n > 1 {
				again = fmt.Sprintf("_%d", n)
			}
			name = fmt.Sprintf("%s/%s_%s%s%s%s", folder, base, short, suffix, again, ext)
		}
		taken[strings.ToLower(name)] = true // as most disks of a Mac ignore letter case
		names = append(names, name)
	}
	return names
}

// clean makes s safe as a part of a file name.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
	s = strings.TrimLeft(strings.TrimSpace(s), ".")
	for len(s) > longestName {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}
