// SPDX-License-Identifier: MPL-2.0

package command

import (
	"runtime"
	"testing"
)

func TestHosted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows tells it in another way")
	}
	for value, want := range map[string]bool{"1": true, "": false} {
		t.Setenv("ROOTCELLAR_HOSTED", value)
		if got := New().Hosted; got != want {
			t.Errorf("%q: %t", value, got)
		}
	}
}

func TestAsked(t *testing.T) {
	for _, c := range []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"status"}, true},
		{[]string{"--data-dir", "x", "run"}, true},
		{[]string{"install", "--report", "1"}, true},
		{[]string{"help"}, true},
		{[]string{"--help"}, true},
		{[]string{"sftp-link", "x"}, true}, // which restic starts
		{[]string{"--hidden"}, false},
		{[]string{"--self-test", "status"}, false},
		{[]string{"-Embedding"}, false}, // Windows starts programs so for a notification
		{[]string{`C:\setup.rootcellar`}, false},
	} {
		if got := Asked(c.args); got != c.want {
			t.Errorf("%q: %t", c.args, got)
		}
	}
}
