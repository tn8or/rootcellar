// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"fmt"
	"path"
	"strings"

	"github.com/tn8or/rootcellar/internal/service"
)

// onLinux adds to about what install tells on Linux only, and returns it with the command
// that shows the status.
func onLinux(installed service.Installed, about, status string) (newAbout, newStatus string) {
	if installed.OnlyLoggedIn != nil {
		about += fmt.Sprintf("It runs only while you are logged in, as the system did not allow more: %v.\nTo let it run all the time, use this once:\n\n  sudo loginctl enable-linger \"$USER\"\n\n", installed.OnlyLoggedIn)
	}
	if installed.NoPath != nil {
		about += fmt.Sprintf("Your shell does not know the command rootcellar, as %v.\nWrite the whole path, or log in again if it is in your PATH then.\n", installed.NoPath)
		status = quotedProgram(installed.Program) + strings.TrimPrefix(status, "rootcellar")
	}
	return about, status
}

// keptText tells about the app or program that uninstall leaves, and how to remove it.
func keptText(app string) string {
	what, remove := "program", "delete it"
	if path.Ext(app) == ".app" {
		what, remove = "app", "put it in the Trash"
	} else if path.Dir(app) == "/usr/bin" { // where only a package puts it
		remove = "remove the package rootcellar"
	}
	return fmt.Sprintf("The %s is kept too, as it can still restore your files:\n\n  %s\n\nWhen you no longer need it, %s.", what, app, remove)
}

const lingersText = `
Your programs can still run in the background when you are not logged in, which install may
have turned on. If nothing else needs that, turn it off with

  loginctl disable-linger`
