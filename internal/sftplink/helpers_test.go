// SPDX-License-Identifier: MPL-2.0

package sftplink

import (
	"context"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/sshconf"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

// timeoutEnv replaces connectTimeout.
const timeoutEnv = "ROOTCELLAR_TEST_TIMEOUT"

func TestMain(m *testing.M) {
	if d, err := time.ParseDuration(os.Getenv(timeoutEnv)); err == nil {
		connectTimeout = d
	}
	if len(os.Args) > 1 && os.Args[1] == sshconf.LinkCommand {
		os.Exit(Main(os.Args[2:], os.Stdin, os.Stdout))
	}
	os.Exit(m.Run())
}

func arguments(t *testing.T, f sshconf.Files, target config.Target) []string {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args, err := f.ResticArgs(program, target, 4)
	if err != nil {
		t.Fatal(err)
	}
	return args
}

func newSigner(t *testing.T, kind string) ssh.Signer {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(sshtest.NewKey(t, kind))
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

// serve accepts connections and hands each to handle.
func serve(t *testing.T, handle func(net.Conn)) (port int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(c)
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func runRestic(t *testing.T, r *restic.Runner, args ...string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	return r.Run(ctx, nil, args...)
}
