// SPDX-License-Identifier: MPL-2.0

package main

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"

	_ "github.com/tn8or/rootcellar/desktop/internal/systemdlls"
	"github.com/tn8or/rootcellar/internal/command"
	"github.com/tn8or/rootcellar/internal/service"
)

// withCommand tells that this program is also the command rootcellar.
const withCommand = true

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	getConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	freeConsole           = kernel32.NewProc("FreeConsole")
)

// runCommand does not return if this program was started as the command rootcellar, or as the
// service.
func runCommand() {
	args := os.Args[1:]
	using := consoleUsers()
	if !service.Hosted() && !wantsCommand(args, using) {
		if using == 1 {
			freeConsole.Call() // it was opened for this program, by a Windows without the policy for it
		}
		return
	}
	// Wails has bound this goroutine to the first thread, which would slow down what goes
	// through it, such as all files on their way to the server.
	done := make(chan int)
	go func() { done <- command.Main() }()
	code := <-done
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "\nTo open the window, double-click the program.")
	}
	os.Exit(code)
}

// wantsCommand tells if args are for the command. using is the number of programs that use the
// console of this one. In a shell, which is one of them, everything is for the command that is not
// the window's own. Otherwise only what it knows is, as Windows opens the window with arguments
// of its own when a notification is clicked.
func wantsCommand(args []string, using int) bool {
	if len(args) > 0 && (args[0] == hiddenFlag || args[0] == selfTestFlag) {
		return false
	}
	return using > 1 || command.Asked(args)
}

// consoleUsers returns how many programs use the console of this one, or 0 if it has none.
func consoleUsers() int {
	var ids [2]uint32 // if there are more, Windows only tells how many
	n, _, _ := getConsoleProcessList.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	return int(n)
}
