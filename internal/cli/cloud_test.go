// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/cloud"
	"github.com/tn8or/rootcellar/internal/restic"
)

// noCloud is for a backup that gets no further than to begin.
type noCloud struct{ cloud.Service }

func (noCloud) Close() error { return nil }

// cloudReport makes the report that a backup of folder leaves, and changes it.
func (m *machine) cloudReport(s *session, folder string, change func(*cloud.Report)) {
	m.t.Helper()
	s.withPhotos(s.repo("key")).Backup(m.t.Context(), folder, nil) // which fails, as there is no restic
	files, err := filepath.Glob(filepath.Join(m.dir.Cloud(), "status-*.json"))
	if err != nil || len(files) != 1 {
		m.t.Fatalf("%v, %v", files, err)
	}
	now := time.Now()
	r := cloud.Report{Started: now, At: now, Ended: true, Waiting: 2100, Bytes: 40e9, Free: 11e9, KeepFree: 10e9}
	change(&r)
	b, err := json.Marshal(r)
	if err := errors.Join(err, os.WriteFile(files[0], b, 0o600)); err != nil {
		m.t.Fatal(err)
	}
}

func TestCloudFacts(t *testing.T) {
	m := newMachine(t)
	plain, err := os.ReadFile(m.dir.Config())
	if err != nil {
		t.Fatal(err)
	}
	m.program.Cloud = func(context.Context, string) (cloud.Service, error) { return noCloud{}, nil }
	c := &call{Program: m.program, ctx: t.Context(), dir: m.dir}
	s, err := c.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.cloudFacts(m.folder, false); ok || s.fetchesInPortions() {
		t.Error("it is turned off")
	}
	m.configure(string(plain) + "cloud_files: true\ncloud_keep_free: 30GB\n")
	if s, err = c.loadConfig(); err != nil {
		t.Fatal(err)
	}
	if _, uploading, ok := s.cloudFacts(m.folder, true); ok || !uploading {
		t.Error("there is no report yet")
	}
	if s.alerter().CloudFiles != restic.KnowsCloudFiles {
		t.Error("the advice about files does not follow whether restic knows which are in the cloud")
	}
	const waiting = "Only in the cloud, and not in the backup yet: 2100 files (40.0 GB)"
	for name, tc := range map[string]struct {
		change    func(*cloud.Report)
		runs      bool
		uploading bool
		want      []string
	}{
		"all is there": {func(r *cloud.Report) { r.Waiting = 0 }, false, true, []string{}},
		"no cloud":     {func(r *cloud.Report) { r.Waits = "cloud" }, false, true, []string{waiting}},
		"no space":     {func(r *cloud.Report) { r.Waits = "space" }, false, true, []string{waiting, "Waiting for space: 10 GB must stay free on this computer, and 11.0 GB was free. The next backup tries again."}},
		"fetching":     {func(r *cloud.Report) { r.Ended, r.Doing, r.Fetched = false, cloud.Fetching, 3e9 }, true, false, []string{waiting, "Now: Fetching files that are only in the cloud, 3.0 GB so far"}},
		"pausing":      {func(r *cloud.Report) { r.Ended, r.Doing = false, cloud.Pausing }, true, false, []string{waiting, "Now: " + cloud.Pausing}},
		"freeing":      {func(r *cloud.Report) { r.Ended, r.Doing, r.Fetched = false, cloud.Freeing, 3e9 }, true, false, []string{waiting, "Now: " + cloud.Freeing}},
		"backing up":   {func(r *cloud.Report) { r.Ended, r.Doing = false, cloud.Uploading }, true, true, []string{waiting}},
		"cut off":      {func(r *cloud.Report) { r.Ended, r.Doing = false, cloud.Fetching }, false, true, []string{waiting}},
	} {
		m.cloudReport(s, m.folder, tc.change)
		if facts, uploading, ok := s.cloudFacts(m.folder, tc.runs); !ok || uploading != tc.uploading || !slices.Equal(facts, tc.want) {
			t.Errorf("%s: %q, %v, %v", name, facts, uploading, ok)
		}
	}
	m.cloudReport(s, m.folder, func(*cloud.Report) {})
	m.want(0, "status", nil, waiting)
	if o := m.overview(m.app()); len(o.Folders) != 1 || !slices.Equal(o.Folders[0].Photos, []string{waiting}) {
		t.Errorf("%+v", o.Folders)
	}
	if text := s.cloudWarning(); !onWindows && (!strings.Contains(text, "less than 30 GB free") || !strings.Contains(text, "portions")) {
		t.Error(text)
	}
}
