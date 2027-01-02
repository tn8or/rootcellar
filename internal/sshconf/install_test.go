// SPDX-License-Identifier: MPL-2.0

package sshconf

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

// storageBox is a server that takes a password and has the command of a Storage Box. It sends
// what it was given to added.
func storageBox(t *testing.T, password string, exit byte) (target config.Target, hostKey ssh.PublicKey, added, tried chan string) {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(sshtest.NewKey(t, "ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	added, tried = make(chan string, 9), make(chan string, 9)
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, typed []byte) (*ssh.Permissions, error) {
		tried <- string(typed)
		if string(typed) != password {
			return nil, errors.New("no")
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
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
				_, channels, requests, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(requests)
				for n := range channels {
					channel, requests, err := n.Accept()
					if err != nil {
						return
					}
					for r := range requests {
						r.Reply(r.Type == "exec", nil)
						if r.Type == "exec" {
							b, _ := io.ReadAll(channel)
							added <- string(r.Payload[4:]) + ": " + string(b)
							channel.SendRequest("exit-status", false, []byte{0, 0, 0, exit})
							channel.Close()
						}
					}
				}
			}()
		}
	}()
	return config.Target{Host: "127.0.0.1", User: "u1", Port: l.Addr().(*net.TCPAddr).Port}, signer.PublicKey(), added, tried
}

func TestInstallKey(t *testing.T) {
	target, hostKey, added, tried := storageBox(t, "secret", 0)
	f := Files{Dir: t.TempDir()}
	if err := f.InstallKey(t.Context(), target, "secret"); err == nil || len(tried) != 0 {
		t.Errorf("the password went to a server that is not approved: %v", err)
	}
	if err := f.Pin(target.Host, target.Port, hostKey); err != nil {
		t.Fatal(err)
	}
	if err := f.InstallKey(t.Context(), target, "guess"); !errors.Is(err, ErrPassword) {
		t.Errorf("with a wrong password: %v", err)
	}
	if err := f.InstallKey(t.Context(), target, "secret"); err != nil {
		t.Fatal(err)
	}
	line, err := f.EnsureKey()
	if err != nil {
		t.Fatal(err)
	}
	if got := <-added; got != "install-ssh-key: "+line+"\n" {
		t.Errorf("the server got %q", got)
	}

	// Another server does not get the password.
	for len(tried) > 0 {
		<-tried
	}
	other, err := ssh.NewSignerFromKey(sshtest.NewKey(t, "ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Pin(target.Host, target.Port, other.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err := f.InstallKey(t.Context(), target, "secret"); err == nil || errors.Is(err, ErrPassword) || len(tried) != 0 {
		t.Errorf("the server has changed: %v", err)
	}
}

func TestInstallKeyFails(t *testing.T) {
	target, hostKey, _, _ := storageBox(t, "secret", 1)
	f := Files{Dir: t.TempDir()}
	if err := f.Pin(target.Host, target.Port, hostKey); err != nil {
		t.Fatal(err)
	}
	if err := f.InstallKey(t.Context(), target, "secret"); err == nil || !strings.Contains(err.Error(), "did not add") {
		t.Errorf("the command failed: %v", err)
	}

	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	target.Port = silent.Addr().(*net.TCPAddr).Port
	if err := f.Pin(target.Host, target.Port, hostKey); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := f.InstallKey(ctx, target, "secret"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("without an answer: %v", err)
	}
}

func TestCanInstall(t *testing.T) {
	for host, want := range map[string]bool{"u1-sub1.your-storagebox.de": true, "U1.Your-StorageBox.de.": true, "your-storagebox.de.example.com": false, "example.com": false} {
		if got := CanInstall(config.Target{Host: host, Port: 23}); got != want {
			t.Errorf("%s: %v", host, got)
		}
		if CanInstall(config.Target{Host: host, Port: 22}) {
			t.Errorf("%s: on the port that has no commands", host)
		}
	}
}
