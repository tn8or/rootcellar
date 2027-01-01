// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
)

// withSnapshot makes a know a snapshot, as after Snapshots.
func withSnapshot(a *App, s restic.Snapshot) *App {
	a.history.snapshots = map[string]restic.Snapshot{s.ID: s}
	return a
}

func TestNewPlace(t *testing.T) {
	made := time.Date(2026, 12, 30, 18, 13, 0, 0, time.Local)
	a := withSnapshot(newMachine(t).app(), restic.Snapshot{ID: "one", Time: made})
	dir := t.TempDir()
	want := func(name string) {
		t.Helper()
		if got, err := a.NewPlace("one", dir); err != nil || got != filepath.Join(dir, name) {
			t.Errorf("%q, %v, want %q", got, err, name)
		}
	}
	want("Files from 30 December 2026")
	if _, err := os.Stat(filepath.Join(dir, "Files from 30 December 2026")); err == nil {
		t.Error("it made the folder")
	}
	if err := os.Mkdir(filepath.Join(dir, "Files from 30 December 2026"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Files from 30 December 2026 (2)"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want("Files from 30 December 2026 (3)")

	desktop, err := paths.Desktop()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.NewPlace("one", ""); err != nil || filepath.Dir(got) != desktop {
		t.Errorf("%q, %v is not in %s", got, err, desktop)
	}
	if _, err := a.NewPlace("two", dir); code(err) != "not-listed" {
		t.Error(err)
	}
}

func TestFileSize(t *testing.T) {
	for bytes, want := range map[int64]string{0: "0 bytes", 1: "1 byte", 999: "999 bytes", 1000: "1 kB", 1499: "1 kB", 45_600: "46 kB", 1_250_000: "1.2 MB", 3e9: "3.0 GB"} {
		if got := fileSize(bytes); got != want {
			t.Errorf("%d: %q, want %q", bytes, got, want)
		}
	}
}

// Each way that a restore ends early tells what is left, and none says that all is there.
func TestRestoreFailed(t *testing.T) {
	stopped, stop := context.WithCancel(t.Context())
	stop()
	failure := func(kind restic.Kind, items ...string) error {
		return &restic.Error{Kind: kind, ExitCode: 1, Message: "the message", Items: items}
	}
	for name, tc := range map[string]struct {
		ctx    context.Context
		err    error
		files  bool // something has come
		code   string
		said   string
		failed int
	}{
		"cancelled":              {stopped, failure(restic.Interrupted), true, "cancelled", "right size but wrong content", 0},
		"cancelled at once":      {stopped, failure(restic.Interrupted), false, "cancelled", "Nothing was restored", 0},
		"full":                   {t.Context(), failure(restic.LocalDiskFull, "/a"), true, "disk-full", "right size but wrong content", 1},
		"offline":                {t.Context(), failure(restic.Offline), true, "not-reachable", "right size but wrong content", 0},
		"offline at once":        {t.Context(), failure(restic.Offline), false, "not-reachable", "Nothing was restored", 0},
		"some":                   {t.Context(), failure(restic.Unknown, "/a", "/b/c"), true, "partly", "2 files could not", 2},
		"one is damaged":         {t.Context(), failure(restic.Damaged, "/a"), true, "partly", "another time", 1},
		"all":                    {t.Context(), failure(restic.Unknown, "/a"), false, "partly", "1 file could not", 1},
		"many":                   {t.Context(), failure(restic.Unknown, strings.Split(strings.Repeat("/a ", 2*failedSent), " ")...), true, "partly", "could not", failedSent},
		"not known which":        {t.Context(), failure(restic.Unknown), true, "other", "right size but wrong content", 0},
		"damaged, without names": {t.Context(), failure(restic.Damaged), true, "damaged", "another time", 0},
		"odd name":               {t.Context(), failure(restic.NotInSnapshot), false, "not-there", "folder that it is in", 0},
	} {
		t.Run(name, func(t *testing.T) {
			into := filepath.Join(t.TempDir(), "into")
			if err := os.MkdirAll(filepath.Join(into, "docs", "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.files {
				if err := os.WriteFile(filepath.Join(into, "docs", "a"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := restoreFailed(tc.ctx, tc.err, into)
			e := Explain(err)
			if e.Code != tc.code || !strings.Contains(e.Text+" "+e.Do, tc.said) || len(got.Failed) != tc.failed {
				t.Errorf("%+v, %+v", got, e)
			}
			_, statErr := os.Stat(into)
			if left := statErr == nil; left != tc.files || (got.Folder == into) != tc.files {
				t.Errorf("the folder is there: %v, and it says %+v", left, got)
			}
			if name == "many" && got.More == 0 {
				t.Error("it does not say that there are more")
			}
		})
	}
}

// A disk that is too small is told before anything is written.
func TestHasRoom(t *testing.T) {
	was := freeSpace
	t.Cleanup(func() { freeSpace = was })
	for _, tc := range []struct {
		free    int64
		err     error
		code    string
		unknown bool
	}{{100, nil, "", false}, {99, nil, "no-room", false}, {0, errors.New("no answer"), "", true}} {
		freeSpace = func(string) (int64, error) { return tc.free, tc.err }
		known, err := hasRoom(100, t.TempDir())
		if code(err) != tc.code || known == tc.unknown {
			t.Errorf("%+v: %v, %v", tc, known, err)
		}
	}
}

func TestRestoreKeepsAwake(t *testing.T) {
	m := newMachine(t)
	var said []bool
	a := m.app()
	a.program.KeepAwake = func(func(error)) func(bool) { return func(on bool) { said = append(said, on) } }
	for _, tc := range []struct {
		setting string
		want    int
	}{{"", 2}, {"keep_awake: false\n", 0}} {
		said = nil
		m.configure("target: '" + filepath.Join(filepath.Dir(m.folder), "backup") + "'\nfolders: [{path: '" + m.folder + "'}]\n" + tc.setting)
		c, err := a.call(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		s, err := c.loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		s.stayAwake()()
		if len(said) != tc.want || tc.want > 0 && (!said[0] || said[1]) {
			t.Errorf("%q: %v", tc.setting, said)
		}
	}
}
