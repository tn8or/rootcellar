// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/tn8or/rootcellar/internal/datadir"
)

// New returns the Manager of this system.
func New() Manager {
	uid := os.Getuid()
	home, err := os.UserHomeDir()
	if err != nil { // such as in a job without HOME
		if u, err := user.Current(); err == nil {
			home = u.HomeDir
		}
	}
	return systemd{
		uid: uid, home: home, root: "/", path: os.Getenv("PATH"),
		dataDir: func() (string, error) {
			dir, err := datadir.Default()
			return string(dir), err
		},
		executable: os.Executable, systemctl: systemctl, owner: owner,
		lingers: lingers, linger: linger, pause: pause,
	}
}

func systemctl(ctx context.Context, args ...string) (output string, code int, err error) {
	if os.Getuid() != 0 {
		args = append([]string{"--user"}, args...)
	}
	return command(ctx, "systemctl", args...)
}

// command runs a program of systemd, which then speaks English.
func command(ctx context.Context, name string, args ...string) (output string, code int, err error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_COLORS=0")
	if os.Getenv("XDG_RUNTIME_DIR") == "" { // as after su; it is where the systemd of the user listens
		cmd.Env = append(cmd.Env, "XDG_RUNTIME_DIR=/run/user/"+strconv.Itoa(os.Getuid()))
	}
	b, err := cmd.CombinedOutput()
	var failed *exec.ExitError
	if ctx.Err() != nil {
		return "", 0, ctx.Err()
	} else if errors.As(err, &failed) {
		return string(b), failed.ExitCode(), nil
	}
	return string(b), 0, err
}

func owner(path string) (int, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("it is not known who owns %s", path)
	}
	return int(s.Uid), nil
}

// lingers looks where systemd-logind notes it, as that also works when nobody is logged in.
func lingers() bool {
	u, err := user.Current()
	return err == nil && exists(filepath.Join("/var/lib/systemd/linger", u.Username))
}

// linger asks for no password, as nobody may be there to answer.
func linger(ctx context.Context) error {
	output, code, err := command(ctx, "loginctl", "--no-ask-password", "enable-linger", strconv.Itoa(os.Getuid()))
	if err != nil || code == 0 {
		return err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	return errors.New(line)
}
