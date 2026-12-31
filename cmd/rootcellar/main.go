// SPDX-License-Identifier: MPL-2.0

// Command rootcellar takes encrypted backups of folders with restic.
package main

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
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/sftplink"
	"github.com/tn8or/rootcellar/internal/sshconf"
)

func main() { os.Exit(start(newProgram(), os.Args[1:])) }

func newProgram() cli.Program {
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
		Service: service.New(),
		Hosted:  os.Getenv(service.HostedEnv) == "1",
	}
}

func secretStore(dir string, inFolder bool) secrets.Store {
	if inFolder {
		return secrets.InFolder(dir)
	}
	return secrets.Default(dir)
}

// start runs the program until it is done or asked to stop. A second signal ends it
// at once.
func start(p cli.Program, args []string) int {
	if len(args) > 0 && args[0] == sshconf.LinkCommand { // restic starts this, not a person
		return sftplink.Main(args[1:], os.Stdin, os.Stdout)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)
	return p.Main(ctx, args)
}
