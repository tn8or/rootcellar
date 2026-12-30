// SPDX-License-Identifier: MPL-2.0

//go:build darwin || windows

package awake

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// asked tells whether the system lists our request.
func asked(t *testing.T) bool {
	t.Helper()
	cmd, mark := exec.Command("/usr/bin/pmset", "-g", "assertions"), "caffeinate"
	if runtime.GOOS == "windows" {
		cmd, mark = exec.Command("powercfg", "/requests"), reason
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Skipf("the system does not tell, as without administrator rights: %v: %s", err, out)
	}
	return strings.Contains(string(out), mark)
}

func TestSystemKnowsTheRequest(t *testing.T) {
	if asked(t) {
		t.Skip("something else asks for the same")
	}
	release, err := hold()
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !asked(t); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			release()
			t.Fatal("the system does not list the request")
		}
	}
	release()
	for deadline := time.Now().Add(10 * time.Second); asked(t); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the request is still there")
		}
	}
	t.Logf("on mains power: %v", onMains())
}
