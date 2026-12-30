//go:build !windows

// Trial for ROOT-5: launchd starts this, and it runs one command, as Rootcellar runs restic.
package main

import (
	"os"
	"os/exec"
)

var version = "1"

func main() {
	_ = version
	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.Stdout.WriteString("ended with " + err.Error() + "\n")
	}
}
