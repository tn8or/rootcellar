// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/s3test"
	"github.com/tn8or/rootcellar/internal/secrets"
)

// wantNoSecret looks for the secret of the bucket where it must not be.
func (w *world) wantNoSecret(output string) {
	w.t.Helper()
	if strings.Contains(output, s3test.Secret) {
		w.t.Errorf("the secret is shown:\n%s", output)
	}
	err := filepath.WalkDir(string(w.data), func(path string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if text, err := os.ReadFile(path); err == nil && strings.Contains(string(text), s3test.Secret) {
			w.t.Errorf("%s has the secret", path)
		}
		return nil
	})
	if err != nil {
		w.t.Error(err)
	}
}

func TestEndToEndBucket(t *testing.T) {
	t.Parallel()
	w, s := newWorld(t), s3test.New(t)
	w.configure("target: " + s.Target("my laptop") + "\nfolders: [{path: '" + w.docs + "'}]\n")
	file := filepath.Join(w.docs, "a")
	w.write(file, "a")

	// Nothing is stored until the storage accepts it.
	w.answers = []string{s3test.KeyID, "wrong"}
	w.want(1, words("setup"), "access key ID", "does not accept")
	w.want(1, words("backup"), "not set up")

	w.answers = []string{s3test.KeyID, "wrong", s3test.KeyID, " " + s3test.Secret + " "}
	output := w.want(0, words("setup"), "does not accept", "Setup is done")
	w.wantNoSecret(output)
	w.want(0, words("backup"), "1 new")
	w.want(0, []string{"restore", "latest", file, "--to", filepath.Join(w.dir, "restored")})
	w.wantFile(filepath.Join(w.dir, "restored", "a"), "a")
	if len(s.Names("my laptop/config")) != 1 {
		t.Errorf("the bucket has %v", s.Names(""))
	}
	w.want(0, words("status"), "s3:"+s.URL+"/backups/my%20laptop")

	// Each kind of failure has its own text.
	s.Set(func(s *s3test.State) { s.NoBucket = true })
	w.want(1, words("backup"), "has no bucket")
	w.want(0, words("status"), "PROBLEM", "the bucket for the backups is not there")
	s.Set(func(s *s3test.State) { s.NoBucket, s.Down = false, true })
	w.want(1, words("backup"), "does not answer")
	w.want(0, words("status"), "cannot be reached")
	s.Set(func(s *s3test.State) { s.Down, s.Keys.ID, s.Keys.Secret = false, "NEWKEYID", "new-secret" })
	w.want(1, words("backup"), "setup --bucket-key", "name of the bucket in the configuration")
	w.want(0, words("status"), "rejects the access key")

	// The person gets a new key.
	w.answers = []string{"NEWKEYID", "new-secret"}
	w.want(0, words("setup --bucket-key"), "already set up")
	w.want(0, words("backup"))
	w.answers = []string{""}
	w.want(0, words("setup --bucket-key"), "the old one is kept")
	w.want(0, words("backup"))

	w.want(1, words("trust-server"), "do not go to a server")
}

func TestSetupWithoutBucket(t *testing.T) {
	t.Parallel()
	w, s := newWorld(t), s3test.New(t)
	w.configure("target: " + s.Target("pc") + "\nfolders: [{path: '" + w.docs + "'}]\n")
	for name, tc := range map[string]struct {
		change func(*s3test.State)
		want   string
	}{
		"no bucket": {func(s *s3test.State) { s.NoBucket = true }, "Make the bucket at the storage provider"},
		"down":      {func(s *s3test.State) { s.Down = true }, "online"},
		"read only": {func(s *s3test.State) { s.ReadOnly = true }, "read and write"},
	} {
		t.Run(name, func(t *testing.T) {
			s.Set(func(s *s3test.State) { *s = s3test.State{Keys: s.Keys}; tc.change(s) })
			w.answers = []string{s3test.KeyID, s3test.Secret}
			w.want(1, words("setup"), tc.want)
		})
	}
}

// The storage protects the backups with a rule, so the cleanup has nothing to do.
func TestBucketKeepsBackups(t *testing.T) {
	t.Parallel()
	w, s := newWorld(t), s3test.New(t)
	w.configure("target: " + s.Target("pc") + "\nfolders: [{path: '" + w.docs + "'}]\n")
	w.write(filepath.Join(w.docs, "a"), "a")
	w.answers = []string{s3test.KeyID, s3test.Secret}
	w.setUp()
	w.want(0, words("backup"))
	st := w.state()
	st.TargetKeeps = []string{"forget"}
	if err := st.Save(w.data.State()); err != nil {
		t.Fatal(err)
	}
	w.want(0, words("status"), "a rule against deletion")

	// The old code opens the backups until the rule is gone, and the new one does too.
	s.Set(func(s *s3test.State) { s.Kept = []string{"pc/config", "pc/data/", "pc/keys/", "pc/snapshots/"} })
	w.want(1, words("new-code"), "Keep the new code", "rule")
}

func TestExportImportBucket(t *testing.T) {
	w, s := newPreparer(t), s3test.New(t)
	w.configure("target: " + s.Target("pc") + "\nfolders: [{path: ~/Documents}]\n")
	w.answers = []string{s3test.KeyID, s3test.Secret}
	w.setUp()
	file, password := w.export()

	w.moveTo("bo")
	letter := filepath.Join(w.docs, "letter")
	w.write(letter, "dear me")
	s.Set(func(s *s3test.State) { s.Down = true })
	w.answers = []string{password}
	w.want(1, []string{"import", file}, "The setup is in place", "not finished", "import the same file again")
	s.Set(func(s *s3test.State) { s.Down = false })
	w.answers = []string{password}
	output := w.want(0, []string{"import", file}, "It works")
	w.wantNoSecret(output)
	w.want(0, words("backup"), "1 new")
	restored := filepath.Join(w.dir, "restored")
	w.want(0, []string{"restore", "latest", letter, "--to", restored})
	w.wantFile(filepath.Join(restored, "letter"), "dear me")

	// Of a file that is no longer valid, nothing is left.
	w.moveTo("eve")
	for _, name := range s.Names("pc/keys/") {
		s.Remove(name)
	}
	w.answers = []string{password}
	w.want(1, []string{"import", file}, "no longer valid")
	if left, err := os.ReadDir(string(w.secrets)); err != nil || len(left) > 0 {
		t.Errorf("secrets are left: %v, %v", left, err)
	}
}

// The first setup in the window, from nothing to a backup.
func TestAppNewInBucket(t *testing.T) {
	w, s := newcomer(t), s3test.New(t)
	a, ctx := w.app(), t.Context()
	place := cli.Place{Kind: "bucket", Host: s.URL + "/" + s3test.Bucket + "/", Path: "anna", KeyID: s3test.KeyID}
	for _, p := range []cli.Place{
		{Kind: "bucket", Bucket: "b", KeyID: "id", Secret: "secret"},
		{Kind: "bucket", Host: "s3.example.com", KeyID: "id", Secret: "secret"},
		{Kind: "bucket", Host: "sftp://s3.example.com", Bucket: "b", KeyID: "id", Secret: "secret"},
		{Kind: "bucket", Host: "https://id:secret@s3.example.com", Bucket: "b", KeyID: "id", Secret: "secret"},
		{Kind: "bucket", Host: "https://s3.example.com/a", Bucket: "b", KeyID: "id", Secret: "secret"},
		{Kind: "bucket", Host: "s3.example.com", Bucket: "a/b", KeyID: "id", Secret: "secret"},
		{Kind: "bucket", Host: "s3.example.com", Bucket: "b", Path: "../c", KeyID: "id", Secret: "secret"},
		{Kind: "bucket", Host: "s3.example.com", Bucket: "b", Secret: "secret"},
		place, // no secret, and none from before
	} {
		_, err := a.SetPlace(ctx, p)
		if err == nil {
			t.Errorf("%+v was taken", p)
		}
		wantCode(t, err, "bad-place")
		if e := cli.Explain(err); strings.Contains(e.Text+e.Do, "id:secret") {
			t.Errorf("the secret is in %+v", e)
		}
	}
	wantGone(t, w.data.Config())

	place.Secret = "wrong"
	begun, err := a.SetPlace(ctx, place)
	wantNext(t, begun, err, "check")
	_, err = a.CheckPlace(ctx)
	wantCode(t, err, "access-key")
	place.Secret = s3test.Secret
	begun, err = a.SetPlace(ctx, place)
	wantNext(t, begun, err, "check")
	want := cli.Place{Kind: "bucket", Host: s.URL, Bucket: s3test.Bucket, Path: "anna", KeyID: s3test.KeyID}
	if begun.Place != want || !strings.Contains(begun.Where, "the bucket backups") {
		t.Errorf("got %+v, want %+v", begun, want)
	}
	// The page does not get the secret, so without one it stays the same.
	begun, err = a.SetPlace(ctx, begun.Place)
	wantNext(t, begun, err, "check")
	if begun.Place != want {
		t.Errorf("again: %+v", begun)
	}
	s.Set(func(s *s3test.State) { s.NoBucket = true })
	_, err = a.CheckPlace(ctx)
	wantCode(t, err, "no-bucket")
	s.Set(func(s *s3test.State) { s.NoBucket, s.Down = false, true })
	_, err = a.CheckPlace(ctx)
	wantCode(t, err, "not-reachable")
	s.Set(func(s *s3test.State) { s.Down, s.ReadOnly = false, true })
	checked, err := a.CheckPlace(ctx)
	wantCode(t, err, "")
	if checked.HasBackups {
		t.Error("an empty bucket has backups")
	}
	w.onlyDocs(a)
	_, err = a.NewCode(ctx)
	wantCode(t, err, "access-key", "write")
	s.Set(func(s *s3test.State) { s.ReadOnly = false })
	code, err := a.NewCode(ctx)
	wantCode(t, err, "")
	if code.Address != "s3:"+s.URL+"/backups/anna" {
		t.Errorf("the address is %q", code.Address)
	}
	_, err = a.ConfirmCode(ctx, code.Code)
	wantCode(t, err, "")
	w.write(filepath.Join(w.docs, "a"), "a")
	w.want(0, words("backup"), "1 new")
	w.wantNoSecret("")

	// Old backups of a folder that is no longer backed up cannot be deleted against the rule.
	s.Set(func(s *s3test.State) { s.Kept = []string{"anna/snapshots/"} })
	st := w.state()
	st.TargetKeeps = []string{"forget"}
	if err := st.Save(w.data.State()); err != nil {
		t.Fatal(err)
	}
	o, err := a.Overview(ctx)
	if err != nil || !slices.ContainsFunc(o.Notes, func(n cli.Note) bool { return n.Code == "storage-keeps" }) {
		t.Errorf("%+v, %v", o.Notes, err)
	}
}

// Another place leaves no key behind.
func TestAppNewLeavesBucket(t *testing.T) {
	w := newcomer(t)
	a := w.app()
	got, err := a.SetPlace(t.Context(), cli.Place{Kind: "bucket", Host: "s3.example.com", Bucket: "b", Path: "", KeyID: "id", Secret: "secret"})
	wantNext(t, got, err, "check")
	if got.Place.Host != "https://s3.example.com" || got.Place.Path != "" {
		t.Errorf("%+v", got.Place)
	}
	got, err = a.SetPlace(t.Context(), cli.Place{Kind: "folder", Path: w.disk("usb")})
	wantNext(t, got, err, "check")
	if key, err := w.secrets.Get(secrets.BucketKey); err == nil {
		t.Errorf("the key %q is left", key)
	}
}
