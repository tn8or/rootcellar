// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func newRepo(t *testing.T) *Repo {
	t.Helper()
	r := &Repo{R: realRunner(t), Machine: "machine-1"}
	if err := r.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

// write creates files under dir. Names use slashes; the content is the name.
func write(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func backup(t *testing.T, r *Repo, folder string, excludes ...string) BackupResult {
	t.Helper()
	res, err := r.Backup(t.Context(), folder, excludes)
	if err != nil {
		t.Fatal(err)
	}
	if res.SnapshotID == "" || len(res.Unreadable) != 0 {
		t.Fatalf("result %+v", res)
	}
	return res
}

// backupAt makes a snapshot with the given time.
func backupAt(t *testing.T, r *Repo, folder string, at time.Time) {
	t.Helper()
	err := r.R.Run(t.Context(), nil, "backup", "--json", "--host="+r.Machine, "--time="+at.Local().Format(time.DateTime), folder)
	if err != nil {
		t.Error(err)
	}
}

func snapshots(t *testing.T, r *Repo, folder string) []Snapshot {
	t.Helper()
	s, err := r.Snapshots(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func list(t *testing.T, r *Repo, id string) []Node {
	t.Helper()
	nodes, err := r.List(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

// find returns the node whose path ends in suffix.
func find(t *testing.T, nodes []Node, suffix string) Node {
	t.Helper()
	i := slices.IndexFunc(nodes, func(n Node) bool { return strings.HasSuffix(n.Path, suffix) })
	if i < 0 {
		t.Fatalf("no %q in %v", suffix, nodes)
	}
	return nodes[i]
}

// tree returns the files and folders under dir, with slashes.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(p string, _ os.DirEntry, err error) error {
		if rel, _ := filepath.Rel(dir, p); rel != "." {
			names = append(names, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestBackupAndRestore(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := filepath.Join(t.TempDir(), "My Folder")
	write(t, src, "sub/file with æøå.txt", "other.txt", "empty/x")
	if err := os.Remove(filepath.Join(src, "empty", "x")); err != nil {
		t.Fatal(err)
	}
	res := backup(t, r, src)
	if res.FilesNew != 2 || res.FilesChanged != 0 || res.BytesAdded <= 0 {
		t.Errorf("result %+v", res)
	}
	nodes := list(t, r, res.SnapshotID)
	file := find(t, nodes, "/My Folder/sub/file with æøå.txt")
	if file.Type != "file" || file.Size != int64(len("sub/file with æøå.txt")) || time.Since(file.ModTime) > time.Hour {
		t.Errorf("node %+v", file)
	}

	for _, tc := range []struct {
		suffix string
		want   []string
	}{
		{"/file with æøå.txt", []string{"file with æøå.txt"}},
		{"/My Folder/sub", []string{"sub", "sub/file with æøå.txt"}},
		{"/My Folder/empty", []string{"empty"}},
	} {
		target := filepath.Join(t.TempDir(), "-new", "target")
		if err := r.Restore(t.Context(), res.SnapshotID, find(t, nodes, tc.suffix).Path, target); err != nil {
			t.Fatal(err)
		}
		if got := tree(t, target); !slices.Equal(got, tc.want) {
			t.Errorf("%s: restored %q, want %q", tc.suffix, got, tc.want)
		}
	}

	for _, whole := range []string{"", "/"} {
		target := t.TempDir() // exists and is empty
		if err := r.Restore(t.Context(), res.SnapshotID, whole, target); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(file.Path)))
		if err != nil || string(got) != "sub/file with æøå.txt" {
			t.Errorf("path %q: restored %q, error %v", whole, got, err)
		}
	}

	write(t, src, "third.txt")
	if err := os.WriteFile(filepath.Join(src, "other.txt"), []byte("changed now"), 0o600); err != nil {
		t.Fatal(err)
	}
	if res := backup(t, r, src); res.FilesNew != 1 || res.FilesChanged != 1 {
		t.Errorf("second result %+v", res)
	}
}

func TestRestoreTakesPathLiterally(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	names := []string{"a[b]c", "!x", "$HOME", "-dash", "a,b"}
	if runtime.GOOS != "windows" {
		names = append(names, "a*c", "a?c", "**", `back\slash`, "[", " space ", "a:b")
	}
	for _, name := range names {
		write(t, src, name+"/f", name+"/abc")
	}
	write(t, src, "abc/f", "x/f", "backslash/f")
	id := backup(t, r, src).SnapshotID
	nodes := list(t, r, id)
	for _, name := range names {
		target := filepath.Join(t.TempDir(), "out")
		if err := r.Restore(t.Context(), id, find(t, nodes, "/"+name).Path, target); err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		if got, want := tree(t, target), []string{name, name + "/abc", name + "/f"}; !slices.Equal(got, want) {
			t.Errorf("%q: restored %q", name, got)
		}
		// The same characters in the parent.
		target = filepath.Join(t.TempDir(), "out")
		if err := r.Restore(t.Context(), id, find(t, nodes, "/"+name+"/f").Path, target); err != nil {
			t.Errorf("%q: %v", name, err)
			continue
		}
		if got := tree(t, target); !slices.Equal(got, []string{"f"}) {
			t.Errorf("%q: restored %q, want f", name, got)
		}
	}
}

func TestRestoreMissingPath(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	id := backup(t, r, src).SnapshotID
	file := find(t, list(t, r, id), "/a").Path
	wantError(t, r.Restore(t.Context(), id, file+"b", filepath.Join(t.TempDir(), "out")), Unknown)
}

func TestRestoreRefusesNonEmptyTarget(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	id := backup(t, r, src).SnapshotID
	target := t.TempDir()
	write(t, target, "mine")
	if err := r.Restore(t.Context(), id, "", target); err == nil {
		t.Error("restored into a folder with files")
	}
	if got := tree(t, target); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("target holds %q", got)
	}
	if err := r.Restore(t.Context(), id, "", filepath.Join(target, "mine")); err == nil {
		t.Error("restored into a file")
	}
}

func TestRestoreFailureKinds(t *testing.T) {
	for mode, want := range map[string]Kind{"restore-damaged": Damaged, "restore-full": TargetFull, "restore-path": Unknown} {
		t.Run(mode, func(t *testing.T) {
			r := &Repo{R: fakeRunner(t, mode), Machine: "m"}
			wantError(t, r.Restore(t.Context(), "id", "", filepath.Join(t.TempDir(), "out")), want)
		})
	}
}

func TestExcludes(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "keep.txt", "sub/keep.txt", "node_modules/m.js", "sub/node_modules/m.js", "a.tmp", "sub/b.tmp",
		"-dash", "a,b", "$HOME", "#hash", " space", "Upper.LOG")
	id := backup(t, r, src, "node_modules", "*.tmp", "-dash", "a,b", "$HOME", "#hash", " space", "*.log").SnapshotID
	var got []string
	base := "/" + filepath.Base(src) + "/"
	for _, n := range list(t, r, id) {
		if _, rel, ok := strings.Cut(n.Path, base); ok {
			got = append(got, rel)
		}
	}
	want := []string{"keep.txt", "sub", "sub/keep.txt"}
	if !ignoreCase {
		want = append([]string{"Upper.LOG"}, want...)
	}
	if !slices.Equal(got, want) {
		t.Errorf("saved %q, want %q", got, want)
	}
}

func TestSamePath(t *testing.T) {
	a, b := filepath.Join("x", "Docs"), filepath.Join("x", "docs")
	if !samePath(a, a+string(filepath.Separator)) || samePath(a, filepath.Join(a, "y")) {
		t.Error("paths are not compared cleaned")
	}
	if samePath(a, b) != ignoreCase {
		t.Errorf("letter case: got %v, want %v", !ignoreCase, ignoreCase)
	}
}

func TestBackupSourceMissing(t *testing.T) {
	// The binary does not exist, so starting restic would give another kind.
	r := &Repo{R: &Runner{Bin: filepath.Join(t.TempDir(), "nope")}, Machine: "m"}
	_, err := r.Backup(t.Context(), filepath.Join(t.TempDir(), "gone"), nil)
	wantError(t, err, SourceMissing)
}

func TestBackupWithoutSummary(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "backup-no-summary"), Machine: "m"}
	_, err := r.Backup(t.Context(), t.TempDir(), nil)
	wantError(t, err, Unknown)
}

// Without a machine ID, restic would use the host name or touch every machine.
func TestNoMachine(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "args")}
	if _, err := r.Backup(t.Context(), t.TempDir(), nil); err == nil {
		t.Error("Backup: no error")
	}
	if err := r.Forget(t.Context(), 90, 12); err == nil {
		t.Error("Forget: no error")
	}
	if _, err := r.Snapshots(t.Context(), ""); err == nil {
		t.Error("Snapshots: no error")
	}
}

func TestBackupSymlinkedFolder(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	dir := t.TempDir()
	real, link := filepath.Join(dir, "real"), filepath.Join(dir, "link")
	write(t, real, "a.txt")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("cannot make a symbolic link here:", err)
	}
	find(t, list(t, r, backup(t, r, link).SnapshotID), "/a.txt")
	backup(t, r, link+string(filepath.Separator))
	got := snapshots(t, r, link)
	if len(got) != 2 || !slices.Equal(got[0].Paths, got[1].Paths) {
		t.Errorf("snapshots %+v, want two with the same path", got)
	}

	if err := os.RemoveAll(real); err != nil {
		t.Fatal(err)
	}
	_, err := r.Backup(t.Context(), link, nil)
	wantError(t, err, SourceMissing)
}

// lockOut makes path unreadable, or skips the test.
func lockOut(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(path, 0o700) })
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Skip("cannot make anything unreadable here (Windows, or running as root)")
	}
}

func TestUnreadableFile(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "open.txt", "secret.txt")
	secret := filepath.Join(src, "secret.txt")
	lockOut(t, secret)
	res, err := r.Backup(t.Context(), src, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Unreadable) != 1 || res.Unreadable[0].Path != secret || res.Unreadable[0].Message == "" {
		t.Errorf("unreadable %+v", res.Unreadable)
	}
	find(t, list(t, r, res.SnapshotID), "/open.txt")
}

func TestUnreadableRoot(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	dir := t.TempDir()
	src, link := filepath.Join(dir, "src"), filepath.Join(dir, "link")
	write(t, src, "a.txt")
	if err := os.Symlink(src, link); err != nil {
		t.Skip("cannot make a symbolic link here:", err)
	}
	lockOut(t, src)
	for _, folder := range []string{src, src + "/", link} {
		_, err := r.Backup(t.Context(), folder, nil)
		wantError(t, err, SourceUnreadable)
	}
	lockOut(t, dir)
	_, err := r.Backup(t.Context(), src, nil)
	wantError(t, err, SourceUnreadable)
}

func TestSnapshotsFilter(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	other := &Repo{R: r.R, Machine: "machine-2"}
	a, b := t.TempDir(), t.TempDir()
	day := func(n int) time.Time { return time.Date(2024, 6, n, 12, 0, 0, 0, time.Local) }
	backupAt(t, r, a, day(20))
	backupAt(t, r, a, day(1))
	backupAt(t, r, b, day(10))
	backupAt(t, other, a, day(5))
	backupAt(t, other, a, day(20))

	times := func(s []Snapshot) (days []int) {
		for _, s := range s {
			if s.ID == "" || len(s.Paths) != 1 {
				t.Errorf("snapshot %+v", s)
			}
			days = append(days, s.Time.Local().Day())
		}
		return days
	}
	if got := times(snapshots(t, r, a)); !slices.Equal(got, []int{1, 20}) {
		t.Errorf("folder: got days %v", got)
	}
	if got := times(snapshots(t, r, "")); !slices.Equal(got, []int{1, 10, 20}) {
		t.Errorf("all: got days %v", got)
	}
	if got := snapshots(t, r, filepath.Join(a, "none")); len(got) != 0 {
		t.Errorf("unknown folder: got %v", got)
	}

	// Forget leaves the other machine alone.
	if err := r.Forget(t.Context(), 3, 0); err != nil {
		t.Fatal(err)
	}
	if got := times(snapshots(t, r, "")); !slices.Equal(got, []int{10, 20}) {
		t.Errorf("after forget: got days %v", got)
	}
	if got := times(snapshots(t, other, "")); !slices.Equal(got, []int{5, 20}) {
		t.Errorf("other machine after forget: got days %v", got)
	}
}

func TestForgetKeeps90DaysThen12Months(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	newest := time.Date(2026, 12, 20, 12, 0, 0, 0, time.Local)
	var all []time.Time
	for days := 0; days <= 600; days += 5 {
		all = append(all, newest.AddDate(0, 0, -days))
	}
	// restic spends most of a second on the password, so run several at once.
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.NumCPU())
	for _, at := range all {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			backupAt(t, r, src, at)
		})
	}
	wg.Wait()
	if got := len(snapshots(t, r, src)); got != len(all) {
		t.Fatalf("made %d snapshots, want %d", got, len(all))
	}
	if err := r.Forget(t.Context(), 90, 12); err != nil {
		t.Fatal(err)
	}

	var want []string
	monthly := 0
	lastMonth := time.Month(0)
	for _, at := range all { // newest first
		firstOfMonth := at.Month() != lastMonth
		lastMonth = at.Month()
		switch {
		case at.After(newest.AddDate(0, 0, -90)):
		case firstOfMonth && at.After(newest.AddDate(0, -12, -90)):
			monthly++
		default:
			continue
		}
		want = append(want, at.Format(time.DateOnly))
	}
	if monthly != 12 {
		t.Fatalf("the test expects %d monthly snapshots, want 12", monthly)
	}
	slices.Reverse(want)
	var got []string
	for _, s := range snapshots(t, r, src) {
		got = append(got, s.Time.Local().Format(time.DateOnly))
	}
	if !slices.Equal(got, want) {
		t.Errorf("kept %q\nwant %q", got, want)
	}
}

func TestForgetAfterLongPause(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	for _, month := range []time.Month{time.March, time.April, time.May} {
		backupAt(t, r, src, time.Date(2024, month, 10, 12, 0, 0, 0, time.Local))
	}
	if err := r.Forget(t.Context(), 90, 12); err != nil {
		t.Fatal(err)
	}
	if got := snapshots(t, r, src); len(got) != 3 {
		t.Errorf("%d snapshots left, want 3", len(got))
	}
}

func TestRenamedMachineStaysInOneGroup(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	backup(t, r, src)
	backup(t, r, src)
	var groups []struct {
		Host string
		Keep []json.RawMessage
	}
	for _, line := range output(t, r.R, "forget", "--json", "--dry-run", "--group-by=host,paths", "--keep-last=9") {
		if err := json.Unmarshal([]byte(line), &groups); err != nil {
			t.Fatal(err)
		}
	}
	if len(groups) != 1 || groups[0].Host != r.Machine || len(groups[0].Keep) != 2 {
		t.Errorf("groups %+v, want one for %q with two snapshots", groups, r.Machine)
	}
}

func TestPruneAfterKilledBackup(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "a")
	backup(t, r, src)
	noise := make([]byte, 8<<20)
	rand.NewChaCha8([32]byte{}).Read(noise)
	if err := os.WriteFile(filepath.Join(src, "big"), noise, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(r.R.Bin, "backup", "--json", "--limit-upload=50", src)
	cmd.Env = r.R.env()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := sync.OnceFunc(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	defer kill()
	locks := func() int {
		n := 0
		entries, err := os.ReadDir(filepath.Join(r.R.Repo, "locks"))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if len(e.Name()) == 64 { // not a temporary file
				n++
			}
		}
		return n
	}
	for deadline := time.Now().Add(time.Minute); locks() == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the backup made no lock")
		}
	}
	// The lock of a running backup is respected.
	wantError(t, r.Prune(t.Context()), Locked)
	wantError(t, r.Forget(t.Context(), 90, 12), Locked)

	kill()
	if locks() == 0 {
		t.Fatal("the killed backup left no lock")
	}
	if err := r.Prune(t.Context()); err != nil {
		t.Errorf("Prune: %v", err)
	}
}

// damagePack overwrites 4 bytes in the largest pack.
func damagePack(t *testing.T, repo string) {
	t.Helper()
	var pack string
	var size int64
	err := filepath.WalkDir(filepath.Join(repo, "data"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil && info.Size() > size {
			pack, size = p, info.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(pack, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(pack)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		b[len(b)/2+i] ^= 0xff
	}
	if err := os.WriteFile(pack, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCheckFindsDamage(t *testing.T) {
	t.Parallel()
	r := newRepo(t)
	src := t.TempDir()
	noise := make([]byte, 200<<10)
	rand.NewChaCha8([32]byte{}).Read(noise)
	if err := os.WriteFile(filepath.Join(src, "noise"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, src, "a")
	id := backup(t, r, src).SnapshotID
	if err := r.Check(t.Context(), 100); err != nil {
		t.Fatal(err)
	}

	damagePack(t, r.R.Repo)
	if err := r.Check(t.Context(), 0); err != nil {
		t.Errorf("a check that reads no data: %v", err)
	}
	wantError(t, r.Check(t.Context(), 100), Damaged)
	wantError(t, r.Restore(t.Context(), id, "", filepath.Join(t.TempDir(), "out")), Damaged)
}

func TestCheckWhenConnectionDrops(t *testing.T) {
	for mode, want := range map[string]Kind{"check-dropped": Offline, "check-dropped-damaged": Damaged} {
		t.Run(mode, func(t *testing.T) {
			wantError(t, (&Repo{R: fakeRunner(t, mode)}).Check(t.Context(), 100), want)
		})
	}
}

func TestKeys(t *testing.T) {
	r := newRepo(t)
	temp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, temp)
	}
	const code = "a second-password $HOME # æ"
	if err := r.AddKey(t.Context(), "recovery", code); err != nil {
		t.Fatal(err)
	}
	if left := tree(t, temp); len(left) != 0 {
		t.Errorf("temporary files left: %q", left)
	}
	keys, err := r.Keys(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(keys, func(k Key) bool { return k.User == "recovery" })
	if len(keys) != 2 || i < 0 || keys[i].Current || !keys[1-i].Current || keys[i].ID == "" {
		t.Fatalf("keys %+v", keys)
	}

	second := *r.R
	second.Password = code
	if err := (&Repo{R: &second}).Open(t.Context()); err != nil {
		t.Errorf("the new key does not open the repository: %v", err)
	}
	if err := r.RemoveKey(t.Context(), keys[1-i].ID); err == nil {
		t.Error("removed the key in use")
	}
	if err := r.RemoveKey(t.Context(), keys[i].ID); err != nil {
		t.Fatal(err)
	}
	wantError(t, (&Repo{R: &second}).Open(t.Context()), WrongPassword)
}

// restic trims the password file, so the key would get another password.
func TestAddKeyRefusesTrimmedPassword(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "args")}
	for _, password := range []string{"", " x", "x\n"} {
		if err := r.AddKey(t.Context(), "u", password); err == nil {
			t.Errorf("%q: no error", password)
		}
	}
}

func TestAddKeyPasswordNotInArgs(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "add-key")}
	if err := r.AddKey(t.Context(), "u", "second-password"); err != nil {
		t.Error(err)
	}
}

func TestOpenNoRepository(t *testing.T) {
	r := &Repo{R: realRunner(t)}
	wantError(t, r.Open(context.Background()), NoRepository)
}

func TestSnapshotsWithoutOutput(t *testing.T) {
	r := &Repo{R: fakeRunner(t, "backup-no-summary"), Machine: "m"}
	if _, err := r.Snapshots(t.Context(), ""); err == nil {
		t.Error("no error")
	}
}
