// SPDX-License-Identifier: MPL-2.0

package sftplink

import (
	"crypto/rand"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/sshconf"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

// The tests with sshd run on Linux only. This one runs on every system.
func TestBackupOverSeveralConnections(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		sshtest.Missing(t, "RESTIC_BIN is not set")
	}
	f := sshconf.Files{Dir: filepath.Join(t.TempDir(), "O'Neil, App Support")}
	if _, err := f.EnsureKey(); err != nil {
		t.Fatal(err)
	}
	host := newSigner(t, "ed25519")
	target := config.Target{User: "me", Host: "127.0.0.1", Port: serveSFTP(t, host, t.TempDir()), Path: "the repo"}
	if err := f.Pin(target.Host, target.Port, host.PublicKey()); err != nil {
		t.Fatal(err)
	}
	f.Traffic = filepath.Join(t.TempDir(), "traffic.json")
	r := &restic.Runner{Bin: bin, Repo: sshconf.RepoURL(target), Password: "test password", CacheDir: t.TempDir(),
		SFTPArgs: arguments(t, f, target), SSHLog: f.LogPath(), Threads: 2, Connections: 4}
	if err := runRestic(t, r, "init"); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	noise := make([]byte, 400<<20)
	rand.Read(noise)
	if err := os.WriteFile(filepath.Join(src, "noise"), noise, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := runRestic(t, r, "backup", "--json", src); err != nil {
		t.Fatal(err)
	}
	t.Logf("%.0f MB/s", 400/time.Since(start).Seconds())
	log, err := os.ReadFile(f.LogPath())
	if err != nil || !strings.Contains(string(log), " 2 connections\n") {
		t.Errorf("log %q, %v", log, err)
	}
	t.Logf("%s", log)
	if got, ok := progress.ReadTraffic(f.Traffic, start, time.Now()); !ok || got.Connections < 1 || got.Bytes == 0 {
		t.Errorf("traffic %+v, %v", got, ok)
	}
	if err := runRestic(t, r, "check", "--read-data"); err != nil {
		t.Error(err)
	}
}

// serveSFTP is an SSH server that lets everybody in, to folder.
func serveSFTP(t *testing.T, key ssh.Signer, folder string) (port int) {
	conf := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
	conf.AddHostKey(key)
	return serve(t, func(c net.Conn) {
		_, channels, requests, err := ssh.NewServerConn(c, conf)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for offered := range channels {
			channel, requests, err := offered.Accept()
			if err != nil {
				return
			}
			go func() {
				for r := range requests {
					r.Reply(r.Type == "subsystem", nil)
				}
			}()
			s, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(folder))
			if err != nil {
				return
			}
			go func() {
				if err := s.Serve(); err != nil && err != io.EOF {
					t.Log(err)
				}
				channel.Close()
			}()
		}
	})
}

// A server with too many connections may hang up at any point. That passes, so it must
// not look like a rejected login.
func TestServerHangsUp(t *testing.T) {
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		sshtest.Missing(t, "RESTIC_BIN is not set")
	}
	host := newSigner(t, "ed25519")
	login := func(c net.Conn) *ssh.ServerConn {
		conf := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
		conf.AddHostKey(host)
		conn, channels, requests, err := ssh.NewServerConn(c, conf)
		if err != nil {
			return nil
		}
		go ssh.DiscardRequests(requests)
		go func() {
			for offered := range channels {
				offered.Reject(ssh.ResourceShortage, "too many")
			}
		}()
		return conn
	}
	for name, handle := range map[string]func(net.Conn){
		"at once":      func(net.Conn) {},
		"after a line": func(c net.Conn) { io.WriteString(c, "SSH-2.0-test\r\n") },
		"after login":  func(c net.Conn) { login(c) },
		"at the session": func(c net.Conn) {
			if conn := login(c); conn != nil {
				conn.Wait()
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := sshconf.Files{Dir: t.TempDir()}
			if _, err := f.EnsureKey(); err != nil {
				t.Fatal(err)
			}
			target := config.Target{User: "me", Host: "127.0.0.1", Port: serve(t, handle), Path: "x"}
			if err := f.Pin(target.Host, target.Port, host.PublicKey()); err != nil {
				t.Fatal(err)
			}
			r := &restic.Runner{Bin: bin, Repo: sshconf.RepoURL(target), Password: "test password", CacheDir: t.TempDir(),
				SFTPArgs: arguments(t, f, target), SSHLog: f.LogPath()}
			if err := runRestic(t, r, "init"); restic.KindOf(err) != restic.Offline {
				t.Errorf("got %v: %v", restic.KindOf(err), err)
			}
		})
	}
}
