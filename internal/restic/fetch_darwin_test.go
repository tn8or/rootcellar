// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The fake restic tells in a file what it may do.
func init() {
	if os.Getenv(fakeEnv) != "fetches" {
		return
	}
	policy, err := iopolicy(getPolicy, 0)
	if err != nil || os.WriteFile(os.Getenv("ROOTCELLAR_FAKE_LOG"), fmt.Append(nil, policy), 0o600) != nil {
		os.Exit(1)
	}
	fmt.Printf(`{"message_type":"summary","total_files_processed":1,"snapshot_id":%q}`+"\n", fakeSnapshot)
	os.Exit(0)
}

// A background job may not fetch files from the cloud and a program in Terminal may, so
// neither may decide what restic does.
func TestResticFetchesAsTheSettingSays(t *testing.T) {
	was, err := iopolicy(getPolicy, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { iopolicy(setPolicy, was) })
	for _, start := range []int32{datalessFilesOff, datalessFilesOn} {
		for cloud, want := range map[bool]int32{false: datalessFilesOff, true: datalessFilesOn} {
			if _, err := iopolicy(setPolicy, start); err != nil {
				t.Fatal(err)
			}
			told := filepath.Join(t.TempDir(), "told")
			t.Setenv("ROOTCELLAR_FAKE_LOG", told)
			r := &Repo{R: fakeRunner(t, "fetches"), Machine: "m", CloudFiles: cloud}
			if _, err := r.Backup(t.Context(), t.TempDir(), nil); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(told); err != nil || string(got) != fmt.Sprint(want) {
				t.Errorf("from %d, cloud files %v: restic has %q, want %d (%v)", start, cloud, got, want, err)
			}
			r.InPortions = true
			if _, err := r.Backup(t.Context(), t.TempDir(), nil); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(told); err != nil || string(got) != fmt.Sprint(datalessFilesOff) {
				t.Errorf("from %d, in portions: restic has %q (%v)", start, got, err)
			}
			if now, err := iopolicy(getPolicy, 0); err != nil || now != start {
				t.Errorf("from %d, cloud files %v: %d afterwards (%v)", start, cloud, now, err)
			}
		}
	}
}

// TestCloudFileOnThisMac needs a file that is only in the cloud, so a person must make one:
// see docs/restic-behaviour.md.
func TestCloudFileOnThisMac(t *testing.T) {
	file := os.Getenv("ROOTCELLAR_CLOUD_FILE")
	if file == "" {
		t.Skip("ROOTCELLAR_CLOUD_FILE is not set")
	}
	onlyInCloud := func() bool {
		info, err := os.Lstat(file)
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Flags&0x40000000 != 0 // SF_DATALESS
	}
	if !onlyInCloud() {
		t.Fatal("the file is on this Mac already")
	}
	policy, err := iopolicy(getPolicy, 0)
	t.Logf("before: policy %d (%v)", policy, err)
	r := &Repo{R: realRunner(t), Machine: "m"}
	if err := r.R.Run(t.Context(), nil, "init", "--json"); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Dir(file)
	has := func(id string) bool {
		nodes, err := r.List(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range nodes {
			if n.Path == ItemPath(file) {
				return true
			}
		}
		return false
	}
	res, err := r.Backup(t.Context(), folder, nil)
	t.Logf("off: %+v, %v", res, err)
	if !onlyInCloud() {
		t.Error("the file was fetched with the setting off")
	}
	if res.SnapshotID != "" && has(res.SnapshotID) {
		t.Error("the file is in the backup with the setting off")
	}
	r.CloudFiles = true
	if res, err = r.Backup(t.Context(), folder, nil); err != nil || len(res.Unreadable) > 0 || !has(res.SnapshotID) {
		t.Errorf("on: %+v, %v", res, err)
	}
	if onlyInCloud() {
		t.Error("the file was not fetched with the setting on")
	}
}
