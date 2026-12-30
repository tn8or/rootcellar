// SPDX-License-Identifier: MPL-2.0

package sftplink

import (
	"crypto/rand"
	"errors"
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

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/sshconf"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

// setUp makes the files in dir for path on s, and lets their key log in.
func setUp(t *testing.T, s *sshtest.Server, dir, path, hostKey string) (sshconf.Files, *restic.Runner) {
	t.Helper()
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		sshtest.Missing(t, "RESTIC_BIN is not set")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	f := sshconf.Files{Dir: dir}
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
	if err := f.Check(target); err != nil {
		t.Fatal(err)
	}
	return f, &restic.Runner{Bin: bin, Repo: sshconf.RepoURL(target), Password: "test password", CacheDir: t.TempDir(), SFTPArgs: arguments(t, f, target), Threads: 4, Connections: 4, SSHLog: f.LogPath()}
}

func TestSFTPWithAwkwardPath(t *testing.T) {
	s := sshtest.Start(t)
	for name, folder := range map[string]string{
		"spaces, comma, apostrophe": "O'Neil, App Support",
		"expansions":                `100% %d ${HOME} $x #1 a\b`,
	} {
		t.Run(name, func(t *testing.T) {
			f, r := setUp(t, s, filepath.Join(t.TempDir(), folder), "repo "+name, "ed25519")
			if err := runRestic(t, r, "init"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(s.Login, "repo "+name, "config")); err != nil {
				t.Errorf("a relative path is not below the login folder: %v", err)
			}
			if _, err := os.Stat(f.LogPath()); err != nil {
				t.Errorf("the connection did not make its log: %v", err)
			}
		})
	}
}

func TestSFTPAbsolutePath(t *testing.T) {
	s := sshtest.Start(t)
	path := filepath.Join(t.TempDir(), "repo")
	_, r := setUp(t, s, t.TempDir(), path, "ed25519")
	if err := runRestic(t, r, "init"); err != nil {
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
			if err := runRestic(t, r, "init"); err != nil {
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
			wantKind(t, runRestic(t, r, "init"), restic.HostKeyChanged, "Host key verification failed")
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
	wantKind(t, runRestic(t, r, "init"), restic.AuthRejected, "Permission denied (publickey")
}

func TestStoppedServer(t *testing.T) {
	s := sshtest.Start(t)
	_, r := setUp(t, s, t.TempDir(), "repo", "ed25519")
	s.Stop()
	wantKind(t, runRestic(t, r, "init"), restic.Offline, "refused")
}

func TestUnknownHostName(t *testing.T) {
	s := sshtest.Start(t)
	f, r := setUp(t, s, t.TempDir(), "repo", "ed25519")
	target := config.Target{User: "u", Host: "nas.invalid", Port: s.Port, Path: "repo"}
	if err := f.Pin(target.Host, target.Port, s.HostKeys["ed25519"]); err != nil {
		t.Fatal(err)
	}
	r.SFTPArgs = arguments(t, f, target)
	wantKind(t, runRestic(t, r, "init"), restic.Offline, "could not connect to nas.invalid")
}

func TestSilentServer(t *testing.T) {
	s := sshtest.Start(t)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	silent := *s
	silent.Port = serve(t, func(net.Conn) { <-release })
	_, r := setUp(t, &silent, t.TempDir(), "repo", "ed25519")
	t.Setenv(timeoutEnv, "1s")
	wantKind(t, runRestic(t, r, "init"), restic.Offline, "timeout")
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
	if err := runRestic(t, r, "init"); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	noise := make([]byte, 40<<20)
	rand.Read(noise)
	if err := os.WriteFile(filepath.Join(src, "noise"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	cutAfter.Store(2 << 20) // of each connection
	err := runRestic(t, r, "backup", "--json", src)
	wantKind(t, err, restic.Offline, "")
	t.Log(err)
}

// One of several connections is lost, and no other can be made. The backup goes on.
func TestLostExtraConnection(t *testing.T) {
	s := sshtest.Start(t)
	var count atomic.Int32
	proxied := *s
	proxied.Port = serve(t, func(client net.Conn) {
		server, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)))
		if err != nil {
			return
		}
		defer server.Close()
		go func() { io.Copy(client, server); client.Close() }()
		limit := int64(math.MaxInt64)
		switch count.Add(1) {
		case 1, 2: // init, and the first of the backup
		case 3:
			limit = 5 << 20
		default:
			return
		}
		io.CopyN(server, client, limit)
	})
	f, r := setUp(t, &proxied, t.TempDir(), "repo", "ed25519")
	if err := runRestic(t, r, "init"); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	noise := make([]byte, 300<<20)
	rand.Read(noise)
	if err := os.WriteFile(filepath.Join(src, "noise"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runRestic(t, r, "backup", "--json", src); err != nil {
		t.Error(err)
	}
	log, err := os.ReadFile(f.LogPath())
	if err != nil || !strings.Contains(string(log), "1 connections, as one was lost") {
		t.Errorf("log %q, %v", log, err)
	}
	t.Logf("%s", log)
	r.SFTPArgs = arguments(t, f, config.Target{User: currentUser(t), Host: "127.0.0.1", Port: s.Port, Path: "repo"})
	if err := errors.Join(f.Pin("127.0.0.1", s.Port, s.HostKeys["ed25519"]), runRestic(t, r, "check", "--read-data")); err != nil {
		t.Error(err)
	}
}

func currentUser(t *testing.T) string {
	t.Helper()
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	return me.Username
}
