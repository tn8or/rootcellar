// SPDX-License-Identifier: MPL-2.0

// Package paths compares and finds places in the file system.
package paths

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// IgnoreCase is set where the usual file systems ignore letter case in names.
const IgnoreCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// Resolve follows the symbolic links in an absolute path, as far as it exists.
func Resolve(path string) string {
	path = filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(Resolve(parent), filepath.Base(path))
}

// Rel returns the path from folder to path, and whether path is folder or inside
// it. Both must be absolute. It does not look at the file system.
func Rel(folder, path string) (rel string, inside bool) {
	outer, inner := split(folder), split(path)
	if len(inner) < len(outer) || !slices.EqualFunc(outer, inner[:len(outer)], Same) {
		return "", false
	}
	return filepath.Join(append([]string{"."}, inner[len(outer):]...)...), true
}

// Same tells whether two paths or names are the same as they are written.
func Same(a, b string) bool {
	return a == b || IgnoreCase && strings.EqualFold(a, b)
}

// split returns the volume and the names in a path.
func split(path string) []string {
	path = filepath.Clean(path)
	volume := filepath.VolumeName(path)
	parts := []string{volume}
	if rest := strings.Trim(path[len(volume):], string(filepath.Separator)); rest != "" {
		parts = append(parts, strings.Split(rest, string(filepath.Separator))...)
	}
	return parts
}
