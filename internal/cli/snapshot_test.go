// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

func setCanSnapshot(t *testing.T, can bool) {
	was := restic.CanSnapshot
	restic.CanSnapshot = func() bool { return can }
	t.Cleanup(func() { restic.CanSnapshot = was })
}

func TestStatusWithoutShadowCopy(t *testing.T) {
	const text = "  Windows could not make a shadow copy, so files that were in use may be missing.\n"
	m := newMachine(t)
	save := func(f state.FolderState) {
		t.Helper()
		st := &state.State{MachineID: "m", RecoveryConfirmed: true, Folders: map[string]state.FolderState{m.folder: f}}
		if err := st.Save(m.dir.State()); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	save(state.FolderState{LastSuccess: now, NoSuccessSince: now, NoSnapshot: "VSS error: no\nPROBLEM"})
	m.want(0, "status", nil, text+"  Details:\n  VSS error: no\n  PROBLEM\n")
	save(state.FolderState{LastSuccess: now, NoSuccessSince: now})
	m.want(0, "status", nil)
	if strings.Contains(m.out.String(), "shadow copy") {
		t.Errorf("said:\n%s", &m.out)
	}
}

func TestSessionUsesShadowCopies(t *testing.T) {
	for _, can := range []bool{false, true} {
		setCanSnapshot(t, can)
		m := newMachine(t)
		s, err := (&call{Program: m.program, dir: m.dir}).loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if repo, alerter := s.repo("key"), s.alerter(); repo.Snapshot != can || alerter.ReadsOpenFiles != can {
			t.Errorf("can %v: %v, %v", can, repo.Snapshot, alerter.ReadsOpenFiles)
		}
	}
}

// The person who looks may lack the rights that the background job has.
func TestStatusKnowsThatTheJobReadsOpenFiles(t *testing.T) {
	setCanSnapshot(t, false)
	const text = "There is no mail about those."
	m := newMachine(t)
	file := `C:\Users\anna\AppData\Local\App\Cookies`
	now := time.Now()
	st := &state.State{MachineID: "m", RecoveryConfirmed: true, Folders: map[string]state.FolderState{
		m.folder: {LastSuccess: now, NoSuccessSince: now, Shadowed: true, FailingFiles: map[string]time.Time{file: now}}}}
	if err := st.Save(m.dir.State()); err != nil {
		t.Fatal(err)
	}
	m.want(0, "status", nil, filepath.Base(file), text)
	m.job.status = service.Status{Installed: true}
	m.want(0, "status", nil, filepath.Base(file))
	if strings.Contains(m.out.String(), text) {
		t.Errorf("with a job, it said:\n%s", &m.out)
	}
}
