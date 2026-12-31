// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// A service has no console, which Windows needs for an interrupt.
func TestRunCancelWithoutConsole(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run", "^TestRunCancel(WhileStarting)?$", "-test.v")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestRunCancel/interrupt") {
		t.Errorf("%v\n%s", err, out)
	}
}
