// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/service"
)

func TestInstallOnlyWhileLoggedIn(t *testing.T) {
	setOnWindows(t, false)
	m := newMachine(t)
	m.job.onlyLoggedIn = errors.New("access denied")
	m.want(0, "install", installedAnew, "only while you are logged in", "access denied", "sudo loginctl enable-linger")
	m.job.onlyLoggedIn = nil
	m.want(0, "install", replacedWhileRunning)
	if strings.Contains(m.out.String(), "logged in") {
		t.Errorf("said:\n%s", &m.out)
	}
}

func TestInstallOutsideThePath(t *testing.T) {
	if onWindows {
		t.Skip("Windows has other quotes")
	}
	m := newMachine(t)
	m.job.noPath = errors.New("/home/anna/.local/bin is not in your PATH")
	m.want(0, "install", installedAnew, "/home/anna/.local/bin is not in your PATH", "  /opt/rootcellar/rootcellar status --data-dir ")
}

func TestUninstallOnLinux(t *testing.T) {
	m := newMachine(t)
	for program, remove := range map[string]string{
		"/usr/bin/rootcellar":              "remove the package",
		"/home/anna/.local/bin/rootcellar": "delete it",
	} {
		m.job.status = service.Status{Installed: true, App: program, Lingers: true}
		m.want(0, "uninstall", []string{"uninstall"}, program, "can still restore", remove, "loginctl disable-linger")
		if strings.Contains(m.out.String(), "Trash") {
			t.Errorf("said:\n%s", &m.out)
		}
	}
	m.job.status = service.Status{Installed: true}
	m.want(0, "uninstall", []string{"uninstall"})
	if strings.Contains(m.out.String(), "linger") {
		t.Errorf("said:\n%s", &m.out)
	}
}
