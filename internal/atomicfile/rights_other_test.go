// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package atomicfile

import (
	"os"
	"testing"
)

// waysToLimit are the ways that a file can have got its rights.
var waysToLimit = map[string]func(path string) error{
	"own":           func(path string) error { return os.Chmod(path, 0o640) },
	"of the folder": func(string) error { return nil },
}

func rights(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().String()
}
