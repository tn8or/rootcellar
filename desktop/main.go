// SPDX-License-Identifier: MPL-2.0

// Command rootcellar-app is the window and the tray icon of Rootcellar. It makes no backups
// itself: the command rootcellar does, in the background. On Windows, both are this program.
package main

import (
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/tn8or/rootcellar/desktop/internal/applog"
)

// number is the version, as in 0.1.42. The build sets it.
var number string

// The arguments of the window itself.
const (
	hiddenFlag   = "--hidden" // see renew
	selfTestFlag = "--self-test"
)

func main() {
	runCommand()
	forgetOrders()
	slog.SetDefault(applog.New(os.Stderr))
	var test *selfTest
	hidden := len(os.Args) == 2 && os.Args[1] == hiddenFlag
	// Windows adds arguments of its own when a notification is clicked, so others are no error.
	if len(os.Args) == 3 && os.Args[1] == selfTestFlag {
		var err error
		if test, err = newSelfTest(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if test == nil { // which leaves nothing of its own
		startLog()
	}
	if problem := cannotRun(); problem != "" {
		if test != nil {
			test.end(problem)
		}
		tellBeforeStart(problem)
		os.Exit(1)
	}
	if err := newShell(test, hidden).app.Run(); err != nil {
		if test != nil {
			test.end(err.Error())
		}
		tellBeforeStart("Rootcellar cannot open its window: " + err.Error())
		os.Exit(1)
	}
}

// startLog also writes to a file what goes wrong in the app, as it is mostly opened without a
// terminal.
func startLog() {
	folder, err := ownFolder()
	if err == nil {
		_, err = applog.Start(folder, os.Stderr)
	}
	if err != nil {
		slog.Warn("the app has no log", "error", err)
	}
}

// forgetOrders removes the environment variables with which another program could make this
// one do something else. Wails has an updater that replaces any file when WAILS_UPDATER_HELPER
// is set, and so with the access to files that macOS has given to Rootcellar. WebView2 can be
// told to open a port. It must be called before application.New.
func forgetOrders() {
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		// Windows does not tell upper and lower case apart.
		if upper := strings.ToUpper(name); strings.HasPrefix(upper, "WAILS_") || strings.HasPrefix(upper, "WEBVIEW2_") {
			os.Unsetenv(name)
		}
	}
}

// version returns what the window shows: the number, and the commit it was made from.
func version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return number
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" && len(s.Value) >= 12 && number != "" {
			return number + " (" + s.Value[:12] + ")"
		}
	}
	return cmp.Or(number, info.Main.Version)
}

// ownFolder is for what the app itself remembers. It is not the data folder of Rootcellar,
// where a file would look like a setup.
func ownFolder() (string, error) {
	if runtime.GOOS == "windows" {
		base, err := os.UserCacheDir() // %LocalAppData%
		return filepath.Join(base, "Rootcellar"), err
	}
	base, err := os.UserConfigDir()
	return filepath.Join(base, "dk.rootcellar.app"), err
}
