// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/photos"
)

// onePhoto is a Photos library with one photo.
type onePhoto struct{}

func (onePhoto) Authorize(context.Context) error { return nil }

func (onePhoto) Assets(context.Context) ([]photos.Asset, error) {
	day := time.Date(2024, 5, 3, 12, 0, 0, 0, time.UTC)
	return []photos.Asset{{ID: "one", Created: day, Modified: day}}, nil
}

func (onePhoto) CloudIDs(context.Context, []string) (map[string]string, error) {
	return map[string]string{"one": "cloud-one"}, nil
}

func (onePhoto) Resources(context.Context, string) ([]photos.Resource, error) {
	return []photos.Resource{{Type: "photo", Name: "IMG_1.HEIC"}}, nil
}

func (onePhoto) Fetch(_ context.Context, _ string, _ photos.Resource, to string, _ int64) (photos.Fetched, error) {
	sum := sha256.Sum256([]byte("a photo"))
	return photos.Fetched{Size: 7, SHA256: hex.EncodeToString(sum[:])}, os.WriteFile(to, []byte("a photo"), 0o600)
}

func (onePhoto) Albums(context.Context) ([]photos.Album, error) { return nil, nil }
func (onePhoto) Space(context.Context) (photos.Space, error) {
	return photos.Space{Free: 1e12, Usable: 1e12}, nil
}
func (onePhoto) Close() error { return nil }

// To the window, the Photos library has a name, and is no folder among Rootcellar's own files.
func TestAppPhotos(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Photos library")
	} else if os.Geteuid() == 0 {
		t.Skip("root can read the placeholders")
	}
	w := newWorld(t)
	w.photos = func(context.Context, string) (photos.Source, error) { return onePhoto{}, nil }
	w.configure("target: '" + filepath.Join(w.dir, "disk", "backup") + "'\nfolders: [{path: '" + w.docs + "'}]\nphotos: {enabled: true}\n")
	w.write(filepath.Join(w.docs, "letter"), "a letter")
	w.setUp().want(0, words("backup"))

	a := w.app()
	o, err := a.Overview(t.Context())
	wantCode(t, err, "")
	if len(o.Folders) != 2 || o.Folders[1].Path != "photos" || !strings.Contains(strings.Join(o.Folders[1].Photos, "\n"), "1 of 1") {
		t.Errorf("%+v", o.Folders)
	}
	h, err := a.Snapshots(t.Context(), "photos")
	wantCode(t, err, "")
	if len(h.Folders) != 1 || h.Folders[0].Folder != "photos" || h.Folders[0].Other {
		t.Fatalf("%+v", h)
	}
	if all, err := a.Snapshots(t.Context(), ""); err != nil || len(all.Folders) != 2 {
		t.Errorf("%+v, %v", all, err)
	}
	snapshot, at := h.Folders[0].Backups[0].ID, h.Folders[0].Path
	var found []string
	for range 3 { // the year, the month, the photo
		all := entries(t, a, snapshot, at)
		at = ""
		for _, e := range all {
			if e.Name == "2024" || e.Name == "05" || strings.HasPrefix(e.Name, "IMG_1") {
				at, found = e.Path, append(found, e.Name)
			}
		}
		if at == "" {
			t.Fatalf("after %q: %+v", found, all)
		}
	}
	into := filepath.Join(w.dir, "back")
	got, err := a.Restore(t.Context(), snapshot, at, into)
	wantCode(t, err, "")
	if got.Files != 1 {
		t.Errorf("%+v", got)
	}
	w.wantFile(filepath.Join(into, got.Name), "a photo")
}
