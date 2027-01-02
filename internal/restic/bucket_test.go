// SPDX-License-Identifier: MPL-2.0

package restic_test

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/bucket"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/s3test"
)

// kept is what a rule against deletion should cover.
var kept = []string{"pc/config", "pc/data/", "pc/keys/", "pc/snapshots/"}

// quick is far less than the 15 minutes that restic tries.
const quick = 30 * time.Second

func bucketRepo(t *testing.T, s *s3test.Server, keys bucket.Keys) *restic.Repo {
	t.Helper()
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("RESTIC_BIN is not set")
		}
		t.Skip("RESTIC_BIN is not set")
	}
	// Somebody else's settings must not reach restic.
	t.Setenv("AWS_SESSION_TOKEN", "not-ours")
	t.Setenv("AWS_DEFAULT_REGION", "nowhere-1")
	c, err := config.Parse([]byte("target: "+s.Target("pc")+"\nfolders: [{path: '"+t.TempDir()+"'}]\n"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &restic.Repo{Machine: "machine", R: &restic.Runner{Bin: bin, Repo: c.Target.BucketURL(), Password: "password", CacheDir: t.TempDir(), Threads: 2, Connections: 3,
		Bucket: &restic.BucketAccess{KeyID: keys.ID, Secret: keys.Secret, Ask: func(ctx context.Context) error { return bucket.Check(ctx, c.Target, keys) }}}}
}

func want(t *testing.T, err error, kind restic.Kind, began time.Time) {
	t.Helper()
	if err == nil || restic.KindOf(err) != kind {
		t.Errorf("got %v (%v), want %v", err, restic.KindOf(err), kind)
	}
	if took := time.Since(began); took > quick {
		t.Errorf("it took %v", took)
	}
	if err != nil && strings.Contains(err.Error(), s3test.Secret) {
		t.Errorf("the error has the secret: %v", err)
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	ok(t, os.WriteFile(path, []byte(content), 0o600))
}

var goodKeys = bucket.Keys{ID: s3test.KeyID, Secret: s3test.Secret}

func TestBucket(t *testing.T) {
	s, ctx := s3test.New(t), t.Context()
	r := bucketRepo(t, s, goodKeys)
	want(t, r.Open(ctx), restic.NoRepository, time.Now())
	ok(t, r.Init(ctx))
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "first")
	first, err := r.Backup(ctx, folder, nil)
	ok(t, err)
	write(t, filepath.Join(folder, "a.txt"), "second")
	second, err := r.Backup(ctx, folder, nil)
	ok(t, err)
	ok(t, r.Check(ctx, 100))

	nodes, err := r.List(ctx, first.SnapshotID)
	ok(t, err)
	to := filepath.Join(t.TempDir(), "restored")
	ok(t, r.Restore(ctx, first.SnapshotID, nodes[len(nodes)-1].Path, to))
	if got, err := os.ReadFile(filepath.Join(to, "a.txt")); err != nil || string(got) != "first" {
		t.Errorf("restored %q, %v", got, err)
	}

	// With the rule, nothing is removed, and restic does not wait.
	s.Set(func(s *s3test.State) { s.Kept = kept })
	began := time.Now()
	want(t, r.RemoveSnapshot(ctx, first.SnapshotID), restic.KeptByTarget, began)
	if locks := s.Names("pc/locks/"); len(locks) > 0 {
		t.Errorf("locks are left: %v", locks)
	}
	write(t, filepath.Join(folder, "b.txt"), "a new file")
	_, err = r.Backup(ctx, folder, nil)
	ok(t, err)
	ok(t, r.Check(ctx, 100))

	// When the rule is taken away, the cleanup works.
	s.Set(func(s *s3test.State) { s.Kept = nil })
	ok(t, r.RemoveSnapshot(ctx, first.SnapshotID))
	ok(t, r.RemoveSnapshot(ctx, second.SnapshotID))
	ok(t, r.Prune(ctx))
	ok(t, r.Check(ctx, 100))
	if got := s.Names("pc/snapshots/"); len(got) != 1 {
		t.Errorf("snapshots: %v", got)
	}
}

// A rule comes into force while there is something to clean up.
func TestBucketPruneWithRule(t *testing.T) {
	s, ctx := s3test.New(t), t.Context()
	r := bucketRepo(t, s, goodKeys)
	ok(t, r.Init(ctx))
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), strings.Repeat("first", 1000))
	first, err := r.Backup(ctx, folder, nil)
	ok(t, err)
	write(t, filepath.Join(folder, "a.txt"), "second")
	_, err = r.Backup(ctx, folder, nil)
	ok(t, err)
	ok(t, r.RemoveSnapshot(ctx, first.SnapshotID))
	s.Set(func(s *s3test.State) { s.Kept = kept })
	began := time.Now()
	want(t, r.Prune(ctx), restic.KeptByTarget, began)
	ok(t, r.Check(ctx, 100)) // it was stopped in the middle, and nothing is broken
	_, err = r.Backup(ctx, folder, nil)
	ok(t, err)
}

func TestBucketFailures(t *testing.T) {
	s, ctx := s3test.New(t), t.Context()
	r := bucketRepo(t, s, goodKeys)
	ok(t, r.Init(ctx))
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "content")
	backup := func(r *restic.Repo) error { _, err := r.Backup(ctx, folder, nil); return err }

	began := time.Now()
	want(t, backup(bucketRepo(t, s, bucket.Keys{ID: s3test.KeyID, Secret: "wrong"})), restic.KeyRejected, began)

	s.Set(func(s *s3test.State) { s.ReadOnly = true })
	began = time.Now()
	want(t, backup(r), restic.KeyRejected, began)

	s.Set(func(s *s3test.State) { s.ReadOnly, s.NoBucket = false, true })
	began = time.Now()
	want(t, backup(r), restic.NoBucket, began)

	s.Set(func(s *s3test.State) { s.NoBucket, s.Down = false, true })
	began = time.Now()
	want(t, backup(r), restic.Offline, began)

	// The rule covers too much. restic tries to remove its lock also when it is told to stop.
	restic.StopAfter(t, 2*time.Second)
	s.Set(func(s *s3test.State) { s.Down, s.Kept = false, []string{"pc/"} })
	began = time.Now()
	want(t, backup(r), restic.LocksKept, began)
}

// The storage has got a file, but its answer was lost. restic sends it again, which the rule
// does not allow.
func TestBucketAnswerLost(t *testing.T) {
	s, ctx := s3test.New(t), t.Context()
	r := bucketRepo(t, s, goodKeys)
	ok(t, r.Init(ctx))
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "content")
	var lost atomic.Bool
	s.Set(func(s *s3test.State) {
		s.Kept = kept
		s.Lose = func(r *http.Request) bool {
			return r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/data/") && !lost.Swap(true)
		}
	})
	began := time.Now()
	_, err := r.Backup(ctx, folder, nil)
	want(t, err, restic.Offline, began)
	if !lost.Load() {
		t.Error("no answer was lost")
	}
	_, err = r.Backup(ctx, folder, nil)
	ok(t, err)
	ok(t, r.Check(ctx, 100))
}

func TestBucketStopped(t *testing.T) {
	s := s3test.New(t)
	r := bucketRepo(t, s, goodKeys)
	ok(t, r.Init(t.Context()))
	ctx, cancel := context.WithCancel(t.Context())
	s.Set(func(s *s3test.State) {
		s.Before = func(s *s3test.State, r *http.Request) {
			if strings.Contains(r.URL.Path, "/keys/") {
				cancel()
			}
		}
	})
	want(t, r.Open(ctx), restic.Interrupted, time.Now())
}

// A file of the storage is gone, so what it held cannot be restored.
func TestBucketLostFile(t *testing.T) {
	s, ctx := s3test.New(t), t.Context()
	r := bucketRepo(t, s, goodKeys)
	ok(t, r.Init(ctx))
	folder := t.TempDir()
	write(t, filepath.Join(folder, "a.txt"), "content")
	made, err := r.Backup(ctx, folder, nil)
	ok(t, err)
	for _, name := range s.Names("pc/data/") {
		s.Remove(name)
	}
	r.R.CacheDir = t.TempDir()
	began := time.Now()
	want(t, r.Restore(ctx, made.SnapshotID, restic.ItemPath(filepath.Join(folder, "a.txt")), t.TempDir()), restic.Damaged, began)
	want(t, r.Check(ctx, 0), restic.Damaged, began)
}
