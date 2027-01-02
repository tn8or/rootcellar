// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

// status and the window tell that a backup waits for power, and only then.
func TestTellsThatItWaitsForPower(t *testing.T) {
	long := time.Now().Add(-25 * time.Hour)
	due := state.FolderState{LastSuccess: long, LastAttempt: long, NoSuccessSince: long}
	with := func(change func(*state.FolderState)) state.FolderState {
		f := due
		change(&f)
		return f
	}
	recent := time.Now().Add(-time.Hour)
	for name, tc := range map[string]struct {
		folder    state.FolderState
		onBattery bool // the setting
		plugged   bool
		waits     bool
		cutOff    bool
	}{
		"due":                 {folder: due, waits: true},
		"stopped":             {folder: with(func(f *state.FolderState) { f.LastAttempt, f.NoPower = time.Now(), true }), waits: true, cutOff: true},
		"not due":             {folder: with(func(f *state.FolderState) { f.LastSuccess, f.LastAttempt, f.NoSuccessSince = recent, recent, recent })},
		"asked for":           {folder: with(func(f *state.FolderState) { f.Asked, f.ByPerson = true, true })},
		"plugged in":          {folder: due, plugged: true},
		"the setting changed": {folder: due, onBattery: true},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			if !tc.onBattery {
				m.configure(m.text() + "\non_battery: false\n")
			}
			m.job.status = service.Status{Installed: true, Running: true}
			m.job.takeLock("run"+datadir.Hosted, true)
			m.save(func(st *state.State) { st.Folders[m.folder], st.Unplugged = tc.folder, !tc.plugged })

			o := m.overview(m.app())
			if f := o.Folders[0]; f.NoPower != tc.waits || f.CutOff != tc.cutOff || tc.waits && (f.Next != "" || f.Progress != nil) {
				t.Errorf("the window: %+v", f)
			}
			if o.Level != "ok" {
				t.Errorf("%s: %s", o.Level, o.Headline)
			}
			m.want(0, "status", nil)
			if got := strings.Contains(m.out.String(), "Waiting until this computer is plugged in"); got != tc.waits {
				t.Errorf("status:\n%s", &m.out)
			}
		})
	}
}
