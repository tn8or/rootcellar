// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
)

// New returns the Manager of this system.
func New() Manager {
	return launchAgent{
		uid: os.Getuid(), shared: "/Applications",
		homeDir: os.UserHomeDir, executable: os.Executable,
		launchctl: launchctl, replace: mover{exchange: exchange, rename: os.Rename}.replaceApp, pause: pause,
	}
}

func launchctl(ctx context.Context, args ...string) (output string, code int, err error) {
	b, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	var failed *exec.ExitError
	if ctx.Err() != nil {
		return "", 0, ctx.Err()
	} else if errors.As(err, &failed) {
		return string(b), failed.ExitCode(), nil
	}
	return string(b), 0, err
}
