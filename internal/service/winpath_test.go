// SPDX-License-Identifier: MPL-2.0

package service

import (
	"errors"
	"strings"
	"testing"
)

func TestPathOfTheComputer(t *testing.T) {
	const ours = `C:\Program Files\Rootcellar`
	for before, want := range map[string]string{
		"":                             ours,
		`%SystemRoot%\system32;C:\Go`:  `%SystemRoot%\system32;C:\Go;` + ours,
		`C:\Go;`:                       `C:\Go;;` + ours,
		` C:\Go ;;"C:\a;b"`:            ` C:\Go ;;"C:\a;b";` + ours,
		`C:\Program Files\Rootcellar2`: `C:\Program Files\Rootcellar2;` + ours,
	} {
		got, err := withFolder(before, ours)
		if err != nil || got != want {
			t.Errorf("%q becomes %q, %v, want %q", before, got, err, want)
		}
		if back := withoutFolder(got, ours); back != before {
			t.Errorf("%q becomes %q again, want %q", got, back, before)
		}
		if again, err := withFolder(got, ours); err != nil || again != got {
			t.Errorf("twice: %q, %v", again, err)
		}
	}
	for _, there := range []string{`c:\program files\rootcellar;C:\Go`, `"` + ours + `"`, ours + `\;C:\Go`} {
		if got, err := withFolder(there, ours); err != nil || got != there {
			t.Errorf("%q becomes %q, %v", there, got, err)
		}
	}
	for before, want := range map[string]string{
		`C:\Go;D:\x`: `C:\Go;D:\x`, "": "", ours + `;C:\Go`: `C:\Go`, `C:\Go;` + ours + `;D:\x;`: `C:\Go;D:\x;`, ours + `\bin`: ours + `\bin`,
	} {
		if got := withoutFolder(before, ours); got != want {
			t.Errorf("%q becomes %q, want %q", before, got, want)
		}
	}
	if got, err := withFolder(strings.Repeat("x", maxPath-len(ours)), ours); !errors.Is(err, errPathFull) || got != "" {
		t.Errorf("a full one becomes %d long, %v", len(got), err)
	}
}
