// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFree(t *testing.T) {
	if n, err := Free(t.TempDir()); err != nil || n <= 0 {
		t.Errorf("%d, %v", n, err)
	}
	if n, err := Free(filepath.Join(t.TempDir(), "nothing")); err == nil {
		t.Errorf("a folder that is not there has %d", n)
	}
}

func TestDesktop(t *testing.T) {
	got, err := Desktop()
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(got); err != nil || !info.IsDir() || !filepath.IsAbs(got) {
		t.Errorf("%s: %v", got, err)
	}
}
