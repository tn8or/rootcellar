// SPDX-License-Identifier: MPL-2.0

// Package command is the command rootcellar. It is a program of its own, and on Windows it is in
// the same program as the window.
package command

import (
	"context"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/awake"
	"github.com/tn8or/rootcellar/internal/bundle"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/sftplink"
	"github.com/tn8or/rootcellar/internal/sshconf"
)

// Main runs the command with the arguments of this program, also as the background job, and
// returns the exit code.
func Main() int {
	p := New()
	code, hosted := service.Host(func(ctx context.Context) int { return p.Main(ctx, os.Args[1:]) })
	if !hosted {
		code = Start(p, os.Args[1:])
	}
	return code
}

// Asked tells whether args are for the command, and not for the window.
func Asked(args []string) bool {
	return len(args) > 0 && args[0] == sshconf.LinkCommand || cli.Asked(args)
}

// New returns the program with the parts that it has on a real computer.
func New() cli.Program {
	version := "unknown"
	if info, ok := debug.ReadBuildInfo(); ok {
		version = info.Main.Version
	}
	return cli.Program{
		In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Version: version,
		Secrets: secretStore,
		Restic:  bundle.Ensure,
		Mail: func(cfg config.Alert, password func() (string, error)) alert.Mailer {
			return alert.SMTP{Cfg: cfg, Password: password}
		},
		KeepAwake: func(failed func(error)) func(bool) {
			k := awake.New()
			k.Failed = failed
			return k.Set
		},
		OnBattery: awake.OnBattery,
		Photos:    photos.Opener(),
		Cloud:     photos.CloudOpener(),
		Service:   service.New(),
		Hosted:    service.Hosted(),
		ToolsDir:  service.ToolsDir(),
		Approved:  service.Approval(),
	}
}

func secretStore(dir string, inFolder bool) secrets.Store {
	if inFolder {
		return secrets.InFolder(dir)
	}
	return secrets.Default(dir)
}

// Start runs p until it is done or asked to stop. A second signal ends it
// at once.
func Start(p cli.Program, args []string) int {
	if len(args) > 0 && args[0] == sshconf.LinkCommand { // restic starts this, not a person
		return sftplink.Main(args[1:], os.Stdin, os.Stdout)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	return p.Main(ctx, args)
}
