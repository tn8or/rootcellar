// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"bufio"
	"os"
	"os/exec"
	"strconv"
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

// What the app starts, which has no console, must not show a window.
func TestNoWindow(t *testing.T) {
	const role = "ROOTCELLAR_TEST_WINDOW"
	again := func() *exec.Cmd {
		return exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^TestNoWindow$", "-test.v")
	}
	switch os.Getenv(role) {
	case "restic":
		window, _, _ := kernel.NewProc("GetConsoleWindow").Call()
		t.Logf("window %d.", window)
	case "app":
		t.Setenv(role, "restic")
		cmd := again()
		stopGently(cmd)
		out, err := cmd.CombinedOutput()
		t.Logf("%v\n%s", err, out)
	default:
		t.Setenv(role, "app")
		cmd := again()
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "window 0.") {
			t.Errorf("%v\n%s", err, out)
		}
	}
}

// If this program crashes, restic and our SSH client must not go on.
func TestResticEndsWithTheProgram(t *testing.T) {
	program := exec.Command(os.Args[0])
	program.Env = append(os.Environ(), fakeEnv+"=parent")
	out, err := program.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	pid, notNumber := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || notNumber != nil {
		program.Process.Kill()
		t.Fatalf("said %q, %v", line, err)
	}
	child, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(child)
	if event, err := windows.WaitForSingleObject(child, 0); err != nil || event != uint32(windows.WAIT_TIMEOUT) {
		t.Fatalf("it does not run: %#x, %v", event, err)
	}
	program.Process.Kill()
	program.Wait()
	if event, err := windows.WaitForSingleObject(child, 10_000); err != nil || event != windows.WAIT_OBJECT_0 {
		killChild(t, strconv.Itoa(pid))
		t.Errorf("it goes on: %#x, %v", event, err)
	}
}
