// SPDX-License-Identifier: MPL-2.0

package sshtest

import (
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// Server is an sshd of our own, which needs no root.
type Server struct {
	Port           int
	Login          string                   // the folder an SFTP session starts in
	AuthorizedKeys string                   // the path of its file
	HostKeys       map[string]ssh.PublicKey // by the kind that NewKey takes
	Stop           func()
}

// Start starts a server, which stops at the end of the test.
func Start(t *testing.T) *Server {
	t.Helper()
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		sshd = "/usr/sbin/sshd"
		if _, err := os.Stat(sshd); err != nil {
			Missing(t, "sshd is not installed")
		}
	}
	// sshd run by root wants this folder, which its service normally makes.
	if os.Getuid() == 0 {
		if err := os.MkdirAll("/run/sshd", 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	s := &Server{
		Login:          t.TempDir(),
		AuthorizedKeys: filepath.Join(dir, "authorized_keys"),
		HostKeys:       make(map[string]ssh.PublicKey),
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()

	conf := fmt.Sprintf(`Port %d
ListenAddress 127.0.0.1
AuthorizedKeysFile %s
StrictModes no
UsePAM no
PasswordAuthentication no
PidFile none
Subsystem sftp internal-sftp -d %s
`, s.Port, s.AuthorizedKeys, s.Login)
	for _, kind := range []string{"ed25519", "ecdsa", "rsa"} {
		key := NewKey(t, kind)
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		s.HostKeys[kind] = signer.PublicKey()
		path := filepath.Join(dir, "host_"+kind)
		block, err := ssh.MarshalPrivateKey(key, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		conf += "HostKey " + path + "\n"
	}
	confPath := filepath.Join(dir, "sshd_config")
	if err := os.WriteFile(confPath, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}

	logPath := filepath.Join(dir, "sshd.log")
	cmd := exec.Command(sshd, "-D", "-f", confPath, "-E", logPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	s.Stop = func() {
		if !stopped {
			stopped = true
			cmd.Process.Kill()
			cmd.Wait()
		}
	}
	t.Cleanup(func() {
		s.Stop()
		if t.Failed() {
			log, _ := os.ReadFile(logPath)
			t.Logf("sshd log:\n%s", log)
		}
	})
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(s.Port)))
		if err == nil {
			c.Close()
			return s
		}
		if time.Since(start) > 10*time.Second {
			t.Fatalf("sshd did not start: %v", err)
		}
	}
}
