// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"os"
	"testing"

	"github.com/tn8or/rootcellar/internal/service"
)

var restarted = []string{"stop while run has the lock", "start"}

func TestRestart(t *testing.T) {
	m := newMachine(t)
	m.want(1, "restart", nil, "not installed", `"rootcellar install"`)
	m.want(0, "install", installedAnew)
	m.want(0, "restart", restarted, "Rootcellar is started again in the background", "rootcellar status")
	// One that is stopped is started.
	m.want(0, "stop", []string{"stop while run has the lock"})
	m.want(0, "restart", []string{"stop", "start"}, "Rootcellar is started again in the background")
}

// The job that runs must not be replaced with one that cannot read its configuration.
func TestRestartWithABadConfiguration(t *testing.T) {
	m := newMachine(t)
	m.want(0, "install", installedAnew)
	m.configure("folders: [{path: ~/a, evry: 4h}]\n")
	m.want(1, "restart", nil, "evry", "goes on with the configuration it has")
}

func TestRestartFails(t *testing.T) {
	m := newMachine(t)
	m.want(0, "install", installedAnew)
	m.job.fails = map[string]error{"start": errors.New("the system says no")}
	m.want(1, "restart", restarted, "the system says no", "No backups are made until this is solved")

	m = newMachine(t)
	m.want(0, "install", installedAnew)
	// It stops all the same, but too late.
	m.job.fails = map[string]error{"stop": errors.New("it does not stop")}
	m.job.onNote = func(what string) {
		if what == "stop while run has the lock" {
			m.job.release()
		}
	}
	m.want(1, "restart", restarted, "it does not stop")
}

func TestRestartWithAWindow(t *testing.T) {
	m := newMachine(t)
	m.job.status = service.Status{Installed: true}
	m.job.takeLock("run", true)
	m.want(1, "restart", nil, "window", "Nothing was changed")
}

func TestRestartOfAnotherSetup(t *testing.T) {
	m := newMachine(t)
	other := t.TempDir()
	m.job.status = service.Status{Installed: true, Running: true, DataDir: other}
	m.job.broken = true // or the fake job uses the configuration of this setup
	// The configuration of this setup does not matter.
	if err := os.Remove(m.dir.Config()); err != nil {
		t.Fatal(err)
	}
	m.want(0, "restart", []string{"stop", "start"}, "another setup", other)
}
