// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package atomicfile

import (
	"os"
	"testing"
)

func setRights(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
}

func rights(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().String()
}
