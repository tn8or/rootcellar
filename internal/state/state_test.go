// SPDX-License-Identifier: MPL-2.0

package state

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"testing"
	"time"
)

func load(t *testing.T, path string) *State {
	t.Helper()
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s := load(t, path)
	if !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(s.MachineID) {
		t.Errorf("machine ID %q", s.MachineID)
	}
	if other := load(t, path); other.MachineID == s.MachineID {
		t.Error("two machines got the same ID")
	}
	if s.Folders == nil || s.Problems == nil {
		t.Error("a map is nil")
	}
	want := &State{MachineID: s.MachineID, Folders: map[string]FolderState{}, Problems: map[string]Problem{}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("state %+v is not empty", s)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("Load wrote the file: %v", err)
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "folder", "state.json")
	at := time.Date(2026, 12, 27, 10, 0, 0, 123, time.UTC)
	s := &State{
		MachineID:         "0123456789abcdef0123456789abcdef",
		RecoveryConfirmed: true,
		RecoveryKey:       "id 1",
		PendingKey:        "id 2",
		Folders: map[string]FolderState{"/data/My Folder": {
			LastSuccess: at, LastAttempt: at.Add(time.Hour), NoSuccessSince: at.Add(time.Minute),
			FailingFiles: map[string]time.Time{"/data/My Folder/æ": at},
			Failures:     Failures{Count: 2, Offline: 1, Problems: []string{"folder:/data/My Folder"}, Newest: "target", Text: "refused", At: at.Add(time.Hour)},
		}},
		LastForget: at, LastPrune: at.Add(1), LastTrial: at.Add(2), LastCheck: at.Add(4),
		Prune:         Operation{LastAttempt: at, Failures: Failures{Count: 1, Problems: []string{"repository"}}},
		CleanupPaused: true, Reported: []string{"trial"}, TargetDown: true, TargetFull: []string{"prune"}, LocalDiskFull: true,
		Running: time.Hour,
		Problems: map[string]Problem{"target": {
			Since: at, MailedAt: at.Add(3), Kind: "offline", Mailed: []string{"unknown", "offline"}, Text: "refused",
			LastSuccess: at.Add(1), Running: time.Minute,
		}},
		Solved: map[string]Problem{"damage": {Since: at, Solved: at.Add(5)}},
	}
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	if got := load(t, path); !reflect.DeepEqual(got, s) {
		t.Errorf("loaded %+v, want %+v", got, s)
	}
	if info, err := os.Stat(path); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode())
	}
}

func TestLoadMakesMaps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := (&State{MachineID: "a"}).Save(path); err != nil {
		t.Fatal(err)
	}
	if s := load(t, path); s.Folders == nil || s.Problems == nil {
		t.Error("a map is nil")
	}
}

func TestStateSurvivesDamage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := load(t, path).Save(path); err != nil {
		t.Fatal(err)
	}
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"cut off":       string(whole[:len(whole)/2]),
		"empty":         "",
		"no machine ID": "{}",
		"null":          "null",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if s, err := Load(path); err == nil {
			t.Errorf("%s: loaded %+v", name, s)
		}
	}
}
