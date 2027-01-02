// SPDX-License-Identifier: MPL-2.0

package sshconf

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/config"
)

// ErrPassword means that the server did not accept the password.
var ErrPassword = errors.New("the server rejects the password")

// installCommand is what a Hetzner Storage Box has for adding a key. It reads the key from its
// standard input.
const installCommand = "install-ssh-key"

// CanInstall tells whether InstallKey works for t. A Storage Box only has commands on this port.
func CanInstall(t config.Target) bool { return IsStorageBox(t.Host) && t.Port == 23 }

// IsStorageBox tells whether host is a Storage Box of Hetzner.
func IsStorageBox(host string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSuffix(host, ".")), ".your-storagebox.de")
}

// InstallKey logs in to t with a password, and adds our key to those that it allows. The host
// key must be pinned, as the password would otherwise go to whoever answers. The password is
// not kept.
func (f Files) InstallKey(ctx context.Context, t config.Target, password string) error {
	hostKey, algorithms, err := f.pinned(t.Host, t.Port)
	if err != nil {
		return err
	}
	line, err := f.EnsureKey()
	if err != nil {
		return err
	}
	address := net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })() // as the handshake takes no context

	asked := false
	client, channels, requests, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User:              t.User,
		HostKeyCallback:   ssh.FixedHostKey(hostKey),
		HostKeyAlgorithms: algorithms,
		Auth: []ssh.AuthMethod{ssh.PasswordCallback(func() (string, error) {
			asked = true
			return password, nil
		})},
	})
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil && asked && strings.Contains(err.Error(), "unable to authenticate"):
		return ErrPassword
	case err != nil:
		return fmt.Errorf("%s: %w", address, err)
	}
	c := ssh.NewClient(client, channels, requests)
	defer c.Close()
	session, err := c.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdin = strings.NewReader(line + "\n")
	output, err := session.CombinedOutput(installCommand)
	if ctx.Err() != nil {
		return ctx.Err()
	} else if err != nil {
		return fmt.Errorf("the server did not add the key: %w %s", err, bytes.TrimSpace(output[:min(len(output), 500)]))
	}
	return nil
}
