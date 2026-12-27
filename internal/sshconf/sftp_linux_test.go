// SPDX-License-Identifier: MPL-2.0

package sshconf

import (
	"context"
	"crypto/rand"
	"io"
	"math"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

// setUp makes the files in dir for path on s, and lets their key log in.
func setUp(t *testing.T, s *sshtest.Server, dir, path, hostKey string) (Files, *restic.Runner) {
	t.Helper()
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		sshtest.Missing(t, "RESTIC_BIN is not set")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	f := Files{Dir: dir}
	public, err := f.EnsureKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.AuthorizedKeys, []byte(public+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := config.Target{User: me.Username, Host: "127.0.0.1", Port: s.Port, Path: path}
	if err := f.Pin(target.Host, target.Port, s.HostKeys[hostKey]); err != nil {
		t.Fatal(err)
	}
	if err := f.WriteConfig(target); err != nil {
		t.Fatal(err)
	}
	return f, &restic.Runner{Bin: bin, Repo: RepoURL(target), Password: "test password", CacheDir: t.TempDir(), SFTPArgs: f.ResticArgs(), SSHLog: f.LogPath()}
}

func run(t *testing.T, r *restic.Runner, args ...string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	return r.Run(ctx, nil, args...)
}

func TestSFTPWithAwkwardPath(t *testing.T) {
	s := sshtest.Start(t)
	for name, folder := range map[string]string{
		"spaces, comma, apostrophe": "O'Neil, App Support",
		"expansions":                `100% %d ${HOME} $x #1 a\b`,
	} {
		t.Run(name, func(t *testing.T) {
			f, r := setUp(t, s, filepath.Join(t.TempDir(), folder), "repo "+name, "ed25519")
			if err := run(t, r, "init"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(s.Login, "repo "+name, "config")); err != nil {
				t.Errorf("a relative path is not below the login folder: %v", err)
			}
			if _, err := os.Stat(f.LogPath()); err != nil {
				t.Errorf("ssh did not make its log: %v", err)
			}
		})
	}
}

func TestSFTPAbsolutePath(t *testing.T) {
	s := sshtest.Start(t)
	path := filepath.Join(t.TempDir(), "repo")
	_, r := setUp(t, s, t.TempDir(), path, "ed25519")
	if err := run(t, r, "init"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(path, "config")); err != nil {
		t.Error(err)
	}
}

// The server has all three kinds of host key, and ssh must ask for the pinned one.
func TestSFTPEachHostKeyType(t *testing.T) {
	s := sshtest.Start(t)
	for _, kind := range []string{"ed25519", "ecdsa", "rsa"} {
		t.Run(kind, func(t *testing.T) {
			_, r := setUp(t, s, t.TempDir(), kind, kind)
			if err := run(t, r, "init"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// wantKind also checks that the error shows what ssh said.
func wantKind(t *testing.T, err error, want restic.Kind, reason string) {
	t.Helper()
	if restic.KindOf(err) != want {
		t.Errorf("got kind %d, want %d: %v", restic.KindOf(err), want, err)
	}
	if err != nil && !strings.Contains(err.Error(), reason) {
		t.Errorf("the error does not say %q: %v", reason, err)
	}
}

func TestChangedHostKey(t *testing.T) {
	s := sshtest.Start(t)
	for _, kind := range []string{"ed25519", "ecdsa", "rsa"} {
		t.Run(kind, func(t *testing.T) {
			s.HostKeys[kind] = newSigner(t, kind).PublicKey()
			_, r := setUp(t, s, t.TempDir(), "repo", kind)
			wantKind(t, run(t, r, "init"), restic.HostKeyChanged, "Host key verification failed")
		})
	}
}

func TestRejectedKey(t *testing.T) {
	s := sshtest.Start(t)
	_, r := setUp(t, s, t.TempDir(), "repo", "ed25519")
	other := string(ssh.MarshalAuthorizedKey(newSigner(t, "ed25519").PublicKey()))
	if err := os.WriteFile(s.AuthorizedKeys, []byte(strings.TrimSpace(other)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantKind(t, run(t, r, "init"), restic.AuthRejected, "Permission denied (publickey")
}

func TestStoppedServer(t *testing.T) {
	s := sshtest.Start(t)
	_, r := setUp(t, s, t.TempDir(), "repo", "ed25519")
	s.Stop()
	wantKind(t, run(t, r, "init"), restic.Offline, "Connection refused")
}

func TestUnknownHostName(t *testing.T) {
	s := sshtest.Start(t)
	f, r := setUp(t, s, t.TempDir(), "repo", "ed25519")
	target := config.Target{User: "u", Host: "nas.invalid", Port: s.Port, Path: "repo"}
	if err := f.Pin(target.Host, target.Port, s.HostKeys["ed25519"]); err != nil {
		t.Fatal(err)
	}
	if err := f.WriteConfig(target); err != nil {
		t.Fatal(err)
	}
	wantKind(t, run(t, r, "init"), restic.Offline, "Could not resolve hostname nas.invalid")
}

func TestSilentServer(t *testing.T) {
	s := sshtest.Start(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	silent := *s
	silent.Port = serve(t, func(net.Conn) { <-release })
	f, r := setUp(t, &silent, t.TempDir(), "repo", "ed25519")
	conf := read(t, f.path(configFile))
	if err := os.WriteFile(f.path(configFile), []byte(strings.Replace(conf, "ConnectTimeout 30", "ConnectTimeout 1", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	wantKind(t, run(t, r, "init"), restic.Offline, "timed out")
}

// The connection goes through a proxy, which cuts it in the middle of a backup.
func TestDroppedConnection(t *testing.T) {
	s := sshtest.Start(t)
	var cutAfter atomic.Int64
	cutAfter.Store(math.MaxInt64)
	proxied := *s
	proxied.Port = serve(t, func(client net.Conn) {
		server, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)))
		if err != nil {
			return
		}
		defer server.Close()
		go io.Copy(client, server)
		io.CopyN(server, client, cutAfter.Load())
	})
	_, r := setUp(t, &proxied, t.TempDir(), "repo", "ed25519")
	if err := run(t, r, "init"); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	noise := make([]byte, 40<<20)
	rand.Read(noise)
	if err := os.WriteFile(filepath.Join(src, "noise"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	cutAfter.Store(10 << 20)
	err := run(t, r, "backup", "--json", src)
	wantKind(t, err, restic.Offline, "")
	t.Log(err)
}
