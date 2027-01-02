// SPDX-License-Identifier: MPL-2.0

// Command rootcellar takes encrypted backups of folders with restic.
package main

import (
	"os"

	"github.com/tn8or/rootcellar/internal/command"
)

func main() { os.Exit(command.Main()) }
