// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/photos"
)

func TestPhotos(t *testing.T) {
	m := newMachine(t)
	config, err := os.ReadFile(m.dir.Config())
	if err != nil {
		t.Fatal(err)
	}
	m.configure(string(config) + "photos: {enabled: true}\n")
	m.want(1, "status", nil, "only a Mac has a Photos library")

	m.program.Photos = func(context.Context, string) (photos.Source, error) { return nil, errors.New("no") }
	m.want(0, "status", nil, "\nThe Photos library\n  Last backup: never")
	c := &call{Program: m.program, dir: m.dir}
	s, err := c.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	folder := photos.Folder(m.dir.Photos())
	if f, ok := findFolder(s.cfg.Folders, folder); !ok || f.Every != 24*time.Hour {
		t.Errorf("folders %+v", s.cfg.Folders)
	}
	if _, ok := s.withPhotos(s.repo("key")).(repoWithPhotos); !ok {
		t.Error("the repository does not know the photos")
	}
	for given, want := range map[string]string{"photos": folder, "photos/2024/05/a.jpg": filepath.Join(folder, "2024", "05", "a.jpg"), "photos/../../x": filepath.Join(folder, "x"), "./photos": "./photos"} {
		if got, err := c.expandItem(given); err != nil || got != want {
			t.Errorf("%s is %s, %v, want %s", given, got, err, want)
		}
	}

	now := time.Now()
	report := photos.Report{Started: now, At: now, Ended: true, Total: 1000, Saved: 400, Bytes: 5e9, Failed: 2, Gone: 3, Space: photos.Space{Free: 19e9, Usable: 60e9}, KeepFree: 20e9, Waits: "space"}
	b, err := json.Marshal(report)
	if err := errors.Join(err, os.MkdirAll(m.dir.Photos(), 0o700), os.WriteFile(filepath.Join(m.dir.Photos(), "status.json"), b, 0o600)); err != nil {
		t.Fatal(err)
	}
	m.want(0, "status", nil, "400 of 1000 photos and videos (5.0 GB)", "Could not be fetched: 2.", "No longer in Photos: 3.", "19.0 GB, or 60.0 GB with", "more than 20.0 GB")

	// Turned off, what protects the snapshots stays.
	m.configure(string(config))
	if s, err = c.loadConfig(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.withPhotos(s.repo("key")).(repoWithPhotos); !ok || len(s.cfg.Folders) != 1 {
		t.Errorf("turned off: %v, folders %+v", ok, s.cfg.Folders)
	}
}

func TestPhotosNote(t *testing.T) {
	m := newMachine(t)
	home := t.TempDir()
	if err := errors.Join(os.Remove(filepath.Join(string(m.dir), "home")), m.dir.SetHome(home)); err != nil {
		t.Fatal(err)
	}
	const text = "The Photos library is not backed up as such."
	library := filepath.Join(home, "Pictures", "Photos Library.photoslibrary")
	if err := os.MkdirAll(library, 0o700); err != nil {
		t.Fatal(err)
	}
	m.want(0, "status", nil)
	if strings.Contains(m.out.String(), text) {
		t.Error("told where there is no Photos")
	}
	m.program.Photos = func(context.Context, string) (photos.Source, error) { return nil, errors.New("no") }
	m.want(0, "status", nil, text)
}
