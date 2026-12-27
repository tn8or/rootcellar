// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

// compares tells whether the original is compared here.
var compares = runtime.GOOS == "linux" || runtime.GOOS == "darwin"

func first(int) int { return 0 }

func last(n int) int { return n - 1 }

// slashed returns the path that a snapshot has for a local path.
func slashed(local string) string {
	volume := filepath.VolumeName(local)
	p := filepath.ToSlash(local[len(volume):])
	if volume != "" {
		p = "/" + strings.TrimSuffix(volume, ":") + p
	}
	return p
}

// file returns the node of a file as a backup would store it.
func file(t *testing.T, local string) restic.Node {
	t.Helper()
	info, err := os.Stat(local)
	if err != nil {
		t.Fatal(err)
	}
	changed, _ := changeTime(info)
	return restic.Node{Path: slashed(local), Type: "file", Size: info.Size(), ModTime: info.ModTime(), ChangeTime: changed}
}

func write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// trialRepo has one snapshot, with the file f in a folder. Restores give content.
func trialRepo(t *testing.T, content string) (repo *fakeRepo, original string) {
	t.Helper()
	folder := t.TempDir()
	original = filepath.Join(folder, "f")
	write(t, original, "original")
	repo = &fakeRepo{
		snapshots: []restic.Snapshot{{ID: "1", Time: start, Paths: []string{folder}}},
		nodes:     map[string][]restic.Node{"1": {{Path: slashed(folder), Type: "dir"}, file(t, original)}},
	}
	repo.restore = func(item, target string) error {
		if err := os.MkdirAll(target, 0o700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(target, path.Base(item)), []byte(content), 0o600)
	}
	return repo, original
}

func wantDamaged(t *testing.T, err error, want bool) {
	t.Helper()
	if got := restic.KindOf(err) == restic.Damaged; got != want || err == nil && want {
		t.Errorf("error %v, want damage: %v", err, want)
	}
}

func wantEmpty(t *testing.T, dir string) {
	t.Helper()
	if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
		t.Errorf("left in the temporary folder: %v, error %v", left, err)
	}
}

func TestTrial(t *testing.T) {
	repo, _ := trialRepo(t, "original")
	tmp := t.TempDir()
	restore := repo.restore
	repo.restore = func(item, target string) error {
		info, err := os.Stat(filepath.Dir(target))
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
			t.Errorf("the temporary folder has mode %v", info.Mode())
		}
		if !strings.HasPrefix(target, tmp) {
			t.Errorf("restored to %s, not in %s", target, tmp)
		}
		return restore(item, target)
	}
	if err := Trial(t.Context(), repo, first, tmp); err != nil {
		t.Error(err)
	}
	if n := len(repo.calls); n != 3 {
		t.Errorf("calls %q", repo.calls)
	}
	wantEmpty(t, tmp)
}

func TestTrialDetectsMismatch(t *testing.T) {
	for content, want := range map[string]bool{
		"original":  false,
		"0riginal":  compares, // the same size
		"origina":   true,
		"original2": true,
		"":          true,
	} {
		repo, _ := trialRepo(t, content)
		tmp := t.TempDir()
		err := Trial(t.Context(), repo, first, tmp)
		wantDamaged(t, err, want)
		if want && !strings.Contains(err.Error(), "/f") {
			t.Errorf("%v does not name the file", err)
		}
		var e *restic.Error
		if want && (!errors.As(err, &e) || !e.WrongData) {
			t.Errorf("%v does not say that the data is wrong", err)
		}
		wantEmpty(t, tmp)
	}
}

// Without an original from the backup, only the size can be compared.
func TestTrialWithoutOriginal(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, original string){
		"other time": func(t *testing.T, f string) {
			if err := os.Chtimes(f, start, start); err != nil {
				t.Fatal(err)
			}
		},
		"other size": func(t *testing.T, f string) {
			info, err := os.Stat(f)
			if err != nil {
				t.Fatal(err)
			}
			write(t, f, "longer than before")
			if err := os.Chtimes(f, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		},
		// Such as a photo whose metadata was edited with exiftool -P.
		"other content with the old time": func(t *testing.T, f string) {
			info, err := os.Stat(f)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond) // the clock of some file systems is coarse
			write(t, f, "Original")
			if err := os.Chtimes(f, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		},
		"gone": func(t *testing.T, f string) {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		},
		"now a folder": func(t *testing.T, f string) {
			if err := errors.Join(os.Remove(f), os.Mkdir(f, 0o700)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		repo, original := trialRepo(t, "0riginal")
		change(t, original)
		if err := Trial(t.Context(), repo, first, t.TempDir()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		repo, original = trialRepo(t, "0rigina")
		change(t, original)
		wantDamaged(t, Trial(t.Context(), repo, first, t.TempDir()), true)
	}
}

func TestTrialEmptySnapshot(t *testing.T) {
	tmp := t.TempDir()
	for name, nodes := range map[string][]restic.Node{
		"nothing": nil,
		"no small file": {
			{Path: "/a", Type: "dir"},
			{Path: "/a/link", Type: "symlink"},
			{Path: "/a/large", Type: "file", Size: 100_000_001},
			{Path: "/a/empty", Type: "file"},
			// Not UTF-8, so the name cannot be passed back to restic.
			{Path: "/a/x\ufffd/f", Type: "file", Size: 1},
		},
	} {
		repo := &fakeRepo{
			snapshots: []restic.Snapshot{{ID: "1", Paths: []string{"/a"}}},
			nodes:     map[string][]restic.Node{"1": nodes, "other": nil},
		}
		if err := Trial(t.Context(), repo, first, tmp); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !slices.Equal(repo.calls, []string{"snapshots", "list 1"}) {
			t.Errorf("%s: calls %q", name, repo.calls)
		}
	}
	// The engine only tries after a successful backup.
	wantDamaged(t, Trial(t.Context(), &fakeRepo{}, first, tmp), true)
}

func TestTrialPicks(t *testing.T) {
	sized := func(path string, size int64) restic.Node { return restic.Node{Path: path, Type: "file", Size: size} }
	repo := &fakeRepo{
		// Oldest first, as Snapshots returns them.
		snapshots: []restic.Snapshot{
			{ID: "a1", Paths: []string{"/a"}},
			{ID: "b1", Paths: []string{"/b"}},
			{ID: "c1", Paths: []string{"/c"}},
			{ID: "a2", Paths: []string{"/a"}},
			{ID: "c2", Paths: []string{"/c"}},
		},
		nodes: map[string][]restic.Node{
			"a2": {{Path: "/a", Type: "dir"}, sized("/a/1", 1), sized("/a/large", 100_000_001), sized("/a/2", 100_000_000)},
			"b1": {sized("/b/1", 1)},
			"c2": {{Path: "/c", Type: "dir"}},
		},
	}
	stop := errors.New("stop")
	picked := map[string]bool{}
	repo.restore = func(string, string) error {
		picked[repo.calls[len(repo.calls)-1]] = true
		return stop
	}
	// Every combination of a folder and a file.
	for i := range 24 {
		repo.calls = nil
		n := i
		err := Trial(t.Context(), repo, func(max int) int {
			r := n % max
			n /= max
			return r
		}, t.TempDir())
		if !errors.Is(err, stop) {
			t.Errorf("pick %d: %v", i, err)
		}
	}
	want := map[string]bool{"restore a2 /a/1": true, "restore a2 /a/2": true, "restore b1 /b/1": true}
	if len(picked) != len(want) || !picked["restore a2 /a/1"] || !picked["restore a2 /a/2"] || !picked["restore b1 /b/1"] {
		t.Errorf("picked %v, want %v", picked, want)
	}
}

// A snapshot from when the clock was wrong stays the newest for years.
func TestTrialSkipsFutureSnapshots(t *testing.T) {
	at := func(id, folder string, days int) restic.Snapshot {
		return restic.Snapshot{ID: id, Paths: []string{folder}, Time: time.Now().AddDate(0, 0, days)}
	}
	repo := &fakeRepo{
		snapshots: []restic.Snapshot{at("a1", "/a", -9), at("a2", "/a", -1), at("a3", "/a", 400), at("b1", "/b", 400), at("b2", "/b", 500)},
		nodes:     map[string][]restic.Node{"x": nil},
	}
	if err := Trial(t.Context(), repo, first, t.TempDir()); err != nil {
		t.Error(err)
	}
	calls := slices.Sorted(slices.Values(repo.calls))
	if want := []string{"list a2", "list b2", "snapshots"}; !slices.Equal(calls, want) {
		t.Errorf("calls %q, want %q", calls, want)
	}
}

// The machine may have stopped in the middle of an earlier trial.
func TestTrialRemovesOldLeftovers(t *testing.T) {
	tmp := t.TempDir()
	old := time.Now().Add(-25 * time.Hour)
	for _, name := range []string{"rootcellar-trial-1/restored", "rootcellar-trial-2", "other"} {
		if err := os.MkdirAll(filepath.Join(tmp, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(tmp, "rootcellar-trial-1", "restored", "f"), "private")
	write(t, filepath.Join(tmp, "rootcellar-trial-file"), "")
	for _, name := range []string{"rootcellar-trial-1", "other", "rootcellar-trial-file"} {
		if err := os.Chtimes(filepath.Join(tmp, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	repo, _ := trialRepo(t, "original")
	if err := Trial(t.Context(), repo, first, tmp); err != nil {
		t.Error(err)
	}
	var left []string
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if want := []string{"other", "rootcellar-trial-2", "rootcellar-trial-file"}; !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
}

func TestTrialFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		call string
		kind restic.Kind
		want restic.Kind
	}{
		"offline":            {"snapshots", restic.Offline, restic.Offline},
		"offline at list":    {"list 1", restic.Offline, restic.Offline},
		"damaged folder":     {"list 1", restic.Damaged, restic.Damaged},
		"offline at restore": {"restore", restic.Offline, restic.Offline},
		"damaged file":       {"restore", restic.Damaged, restic.Damaged},
		"listed, not there":  {"restore", restic.NotInSnapshot, restic.Damaged},
		// The disk of this machine, not the target.
		"disk full":     {"restore", restic.LocalDiskFull, restic.LocalDiskFull},
		"cannot write":  {"restore", restic.Unknown, restic.Unknown},
		"stopped":       {"restore", restic.Interrupted, restic.Interrupted},
		"wrong key now": {"restore", restic.WrongPassword, restic.WrongPassword},
	} {
		repo, original := trialRepo(t, "original")
		if tc.call == "restore" {
			tc.call = "restore 1 " + slashed(original)
		}
		repo.errs = map[string]error{tc.call: failure(tc.kind)}
		tmp := t.TempDir()
		err := Trial(t.Context(), repo, first, tmp)
		if err == nil || restic.KindOf(err) != tc.want {
			t.Errorf("%s: error %v, want kind %d", name, err, tc.want)
		}
		wantEmpty(t, tmp)
	}

	repo, _ := trialRepo(t, "original")
	err := Trial(t.Context(), repo, first, filepath.Join(t.TempDir(), "none"))
	if err == nil || restic.KindOf(err) != restic.Unknown {
		t.Errorf("no temporary folder: %v", err)
	}
	// Something else on the machine, such as a virus scanner, took the file.
	repo.restore = func(string, string) error { return nil }
	if err := Trial(t.Context(), repo, first, t.TempDir()); err == nil || restic.KindOf(err) != restic.Unknown {
		t.Errorf("no restored file: %v", err)
	}
}

func TestTrialWithRestic(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("RESTIC_BIN is not set")
		}
		t.Skip("RESTIC_BIN is not set")
	}
	dir := t.TempDir()
	repo := &restic.Repo{Machine: "m", R: &restic.Runner{
		Bin: bin, Repo: filepath.Join(dir, "repo"), Password: "p", CacheDir: filepath.Join(dir, "cache"),
	}}
	ctx := context.Background()
	if err := repo.Init(ctx); err != nil {
		t.Fatal(err)
	}
	src, tmp := filepath.Join(dir, "My [Folder]"), t.TempDir()
	if err := os.Mkdir(src, 0o700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(src, "a file æ.txt")
	write(t, original, "original")
	if err := os.Chmod(original, 0o400); err != nil { // the copy must still go
		t.Fatal(err)
	}
	if _, err := repo.Backup(ctx, src, nil); err != nil {
		t.Fatal(err)
	}
	if err := Trial(ctx, repo, first, tmp); err != nil {
		t.Error(err)
	}
	wantEmpty(t, tmp)

	// The original is found by its path and times in the snapshot.
	all, err := repo.Snapshots(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := repo.List(ctx, all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	file := nodes[slices.IndexFunc(nodes, func(n restic.Node) bool { return n.Type == "file" })]
	if _, ok := hashOriginal(all[0], file); ok != compares {
		t.Errorf("the original was found: %v, want %v", ok, compares)
	}

	// The repository has lost everything but its list of snapshots.
	if err := os.RemoveAll(filepath.Join(dir, "repo", "data")); err != nil {
		t.Fatal(err)
	}
	wantDamaged(t, Trial(ctx, repo, last, tmp), true)
	wantEmpty(t, tmp)
}
