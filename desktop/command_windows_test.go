// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowOrCommand(t *testing.T) {
	for _, c := range []struct {
		args  []string
		using int
		want  bool
	}{
		{nil, 0, false},                                    // opened from the desktop
		{nil, 1, false},                                    // the same, before Windows 11 24H2
		{nil, 2, true},                                     // in a shell, which tells what there is
		{[]string{"status"}, 2, true},                      // in a shell
		{[]string{"status"}, 1, true},                      // in a console of its own
		{[]string{"install", "--report", "x"}, 0, true},    // started by the window
		{[]string{"statsu"}, 2, true},                      // which says that there is none
		{[]string{"-ToastActivated"}, 0, false},            // a notification
		{[]string{"-ToastActivated"}, 1, false},            // the same, before Windows 11 24H2
		{[]string{"--self-test", "result.json"}, 2, false}, // also in a shell
		{[]string{"--hidden"}, 2, false},
	} {
		if got := wantsCommand(c.args, c.using); got != c.want {
			t.Errorf("%q with %d: %t", c.args, c.using, got)
		}
	}
}

const tellDLL = "tell-uxtheme"

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == tellDLL {
		name := windows.StringToUTF16Ptr("uxtheme.dll")
		var module windows.Handle
		if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, name, &module); err != nil {
			os.Stdout.WriteString(err.Error())
			os.Exit(1)
		}
		path := make([]uint16, windows.MAX_LONG_PATH)
		if _, err := windows.GetModuleFileName(module, &path[0], uint32(len(path))); err != nil {
			os.Stdout.WriteString(err.Error())
			os.Exit(1)
		}
		os.Stdout.WriteString(windows.UTF16ToString(path))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A DLL beside the program is not loaded, as others may have put it there. Wails loads this one
// when the program starts.
func TestWindowLoadsNoDLLBesideIt(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	own, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	copied := filepath.Join(dir, "program.exe")
	for from, to := range map[string]string{own: copied, filepath.Join(system, "uxtheme.dll"): filepath.Join(dir, "uxtheme.dll")} {
		b, err := os.ReadFile(from)
		if err == nil {
			err = os.WriteFile(to, b, 0o700)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command(copied, tellDLL).CombinedOutput()
	if want := filepath.Join(system, "uxtheme.dll"); err != nil || !strings.EqualFold(string(out), want) {
		t.Errorf("%v: %s, want %s", err, out, want)
	}
}

// In a shell, the program is the command, and the shell waits for it.
func TestWindowProgramIsTheCommand(t *testing.T) {
	app := program(t)
	for _, c := range []struct {
		line string
		code int
		want string
	}{
		{"version", 0, "with restic"},
		{"", 2, "To open the window"},
		{"statsu", 2, `"statsu" is not a command`},
	} {
		// cmd is the shell. It gets a console that is not seen, as the runner may have none.
		cmd := exec.Command("cmd")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c ""` + app + `" ` + c.line + `"`, CreationFlags: windows.CREATE_NO_WINDOW}
		out, _ := cmd.CombinedOutput()
		if code := cmd.ProcessState.ExitCode(); code != c.code || !strings.Contains(string(out), c.want) {
			t.Errorf("%q: %d, %s", c.line, code, out)
		}
	}
}

// As when the program is double-clicked: with a console of its own, or with none if Windows
// knows the policy in the manifest.
func TestWindowOpensFromTheDesktop(t *testing.T) {
	app := program(t)
	cmd := exec.Command(app)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	defer func() {
		cmd.Process.Kill()
		<-ended
	}()
	for range 60 {
		select {
		case err := <-ended:
			ended <- err
			t.Fatalf("it ended: %v", err)
		case <-time.After(500 * time.Millisecond):
		}
		if other := findOtherApp(); other != nil {
			// Only a program without a console can use that of another.
			attach := kernel32.NewProc("AttachConsole")
			freeConsole.Call()
			attached, _, err := attach.Call(uintptr(cmd.Process.Pid))
			if attached != 0 {
				freeConsole.Call()
				t.Error("it has a console")
			} else if err != windows.ERROR_INVALID_HANDLE {
				t.Error(err)
			}
			const parent = ^uintptr(0) // ATTACH_PARENT_PROCESS
			attach.Call(parent)
			return
		}
	}
	t.Error("no window")
}

// fromDesktop makes cmd start without a console, as from the desktop.
func fromDesktop(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	return cmd
}
