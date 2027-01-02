// SPDX-License-Identifier: MPL-2.0

// Package sshconf keeps the files that an SSH connection needs: our own key pair and
// the pinned host key of the server.
package sshconf

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/csv"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/config"
)

const (
	keyFile        = "id_ed25519"
	knownHostsFile = "known_hosts"
	logFile        = "ssh.log"
	hostAlias      = "rootcellar"

	// oldConfigFile was for the ssh program, which earlier versions used.
	oldConfigFile = "ssh_config"
)

// LinkCommand is the command of our program that restic starts to connect.
const LinkCommand = "sftp-link"

// hostKeyTypes are the accepted kinds of host key, the preferred one first,
// each with the algorithms that use it.
var hostKeyTypes = []struct {
	keyType    string
	algorithms []string
}{
	{ssh.KeyAlgoED25519, []string{ssh.KeyAlgoED25519}},
	{ssh.KeyAlgoECDSA256, []string{ssh.KeyAlgoECDSA256}},
	{ssh.KeyAlgoECDSA384, []string{ssh.KeyAlgoECDSA384}},
	{ssh.KeyAlgoECDSA521, []string{ssh.KeyAlgoECDSA521}},
	{ssh.KeyAlgoRSA, []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}},
}

// Files are the SSH files in the folder Dir.
type Files struct {
	Dir     string
	Traffic string // the file where connections tell about their traffic, if not empty
	LogDir  string // the folder of the log; Dir if empty
	Tag     string // gives this copy a log of its own; empty means the usual one
}

// EnsureKey makes a key pair if there is none, and returns the public key as a
// line for authorized_keys.
func (f Files) EnsureKey() (publicKey string, err error) {
	b, err := os.ReadFile(f.path(keyFile))
	if errors.Is(err, fs.ErrNotExist) {
		b, err = f.newKey()
	}
	if err == nil {
		err = f.protectKey()
	}
	if err != nil {
		return "", err
	}
	signer, err := ssh.ParsePrivateKey(b)
	if err != nil {
		return "", fmt.Errorf("%s: %w", f.path(keyFile), err)
	}
	return publicLine(signer.PublicKey()), nil
}

func (f Files) newKey() ([]byte, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(key, hostAlias)
	if err != nil {
		return nil, err
	}
	b := pem.EncodeToMemory(block)
	return b, f.write(keyFile, b)
}

// PrivateKey returns the private key as SetPrivateKey takes it. There must be one.
func (f Files) PrivateKey() (pem string, err error) {
	b, err := os.ReadFile(f.path(keyFile))
	return string(b), err
}

// SetPrivateKey puts a key from PrivateKey in place. It never replaces another key.
func (f Files) SetPrivateKey(pem string) error {
	key, err := ssh.ParsePrivateKey([]byte(pem))
	if err != nil {
		return fmt.Errorf("the new SSH key: %w", err)
	}
	if _, err := os.Stat(f.path(keyFile)); errors.Is(err, fs.ErrNotExist) {
		return f.write(keyFile, []byte(pem))
	}
	there, err := f.EnsureKey()
	if err != nil {
		return err
	}
	if there != publicLine(key.PublicKey()) {
		return fmt.Errorf("there is another SSH key in %s", f.path(keyFile))
	}
	return nil
}

// Remove removes a key from PrivateKey and the host key of t, if they are there, and
// what connections have made. Other keys are kept.
func (f Files) Remove(t config.Target, pem string, hostKey ssh.PublicKey) error {
	names := []string{oldConfigFile, logFile}
	if there, err := f.PrivateKey(); err == nil && there == pem {
		names = append(names, keyFile)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, name := range names {
		if err := os.Remove(f.path(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	pinned, err := f.PinnedKey(t.Host, t.Port)
	if err != nil || pinned == nil || publicLine(pinned) != publicLine(hostKey) {
		return err
	}
	kept, err := f.otherHosts(t.Host, t.Port)
	if err != nil {
		return err
	}
	if len(kept) == 0 {
		return os.Remove(f.path(knownHostsFile))
	}
	return f.write(knownHostsFile, kept)
}

// protectKey keeps other users from the private key, if there is one. Whoever has
// it can read and remove the backups. On Windows
// the mode says nothing.
func (f Files) protectKey() error {
	path := f.path(keyFile)
	loose := func() (bool, error) {
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) || runtime.GOOS == "windows" {
			return false, nil
		} else if err != nil {
			return false, err
		}
		return info.Mode().Perm()&0o077 != 0, nil
	}
	if open, err := loose(); err != nil || !open {
		return err
	}
	err := os.Chmod(path, 0o600)
	if open, _ := loose(); err == nil && open { // some disks do not keep the mode
		err = errors.New("the disk does not keep the change")
	}
	if err != nil {
		return fmt.Errorf(`other users can read the SSH key %s, and that could not be changed: %w. Run "chmod 600" on it, or move Rootcellar's data folder to the disk of this computer`, path, err)
	}
	return nil
}

var errGotHostKey = errors.New("got the host key")

// FetchHostKey returns the host key of an SSH server and its fingerprint, for
// the user to compare. It does not try to log in.
func FetchHostKey(ctx context.Context, host string, port int) (key ssh.PublicKey, fingerprint string, err error) {
	address := net.JoinHostPort(host, strconv.Itoa(port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, "", err
	}
	defer conn.Close()
	// The handshake takes no context, so closing the connection has to end it.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	cfg := &ssh.ClientConfig{
		// The handshake ends here, before anything is sent to log in.
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			key = k
			return errGotHostKey
		},
	}
	for _, t := range hostKeyTypes {
		cfg.HostKeyAlgorithms = append(cfg.HostKeyAlgorithms, t.algorithms...)
	}
	_, _, _, err = ssh.NewClientConn(conn, address, cfg)
	switch {
	case key != nil:
		return key, ssh.FingerprintSHA256(key), nil
	case ctx.Err() != nil:
		err = ctx.Err()
	}
	return nil, "", fmt.Errorf("host key of %s: %w", address, err)
}

// Pin makes key the only one accepted from the server.
func (f Files) Pin(host string, port int, key ssh.PublicKey) error {
	kept, err := f.otherHosts(host, port)
	if err != nil {
		return err
	}
	return f.write(knownHostsFile, append(kept, knownHost(host, port)+" "+publicLine(key)+"\n"...))
}

// otherHosts returns the lines of known_hosts that are not about the server.
func (f Files) otherHosts(host string, port int) (kept []byte, err error) {
	old, err := os.ReadFile(f.path(knownHostsFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for line := range bytes.Lines(old) {
		if !bytes.HasPrefix(line, []byte(knownHost(host, port)+" ")) {
			kept = append(kept, line...)
		}
	}
	return kept, nil
}

// Check tells whether there is all that a connection to t needs. It makes a key that
// others can read private again.
func (f Files) Check(t config.Target) error {
	// restic cannot be given such a folder name.
	if unquotable(f.Dir) {
		return fmt.Errorf("the folder %q must not hold a double quote or control characters", f.Dir)
	}
	if err := f.protectKey(); err != nil {
		return err
	}
	_, _, err := f.pinned(t.Host, t.Port)
	return err
}

func unquotable(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r == '"' || unicode.IsControl(r) })
}

// Credentials returns what logs in to the server: our key, the host key that it must
// show, and the algorithms for that.
func (f Files) Credentials(host string, port int) (key ssh.Signer, hostKey ssh.PublicKey, algorithms []string, err error) {
	hostKey, algorithms, err = f.pinned(host, port)
	if err != nil {
		return nil, nil, nil, err
	}
	pem, err := f.PrivateKey()
	if err != nil {
		return nil, nil, nil, err
	}
	key, err = ssh.ParsePrivateKey([]byte(pem))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", f.path(keyFile), err)
	}
	return key, hostKey, algorithms, nil
}

// PinnedKey returns the key that Pin was given for the server, or nil if there is
// none.
func (f Files) PinnedKey(host string, port int) (ssh.PublicKey, error) {
	b, err := os.ReadFile(f.path(knownHostsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	name := knownHost(host, port)
	for line := range bytes.Lines(b) {
		if keyLine, ok := bytes.CutPrefix(line, []byte(name+" ")); ok {
			key, _, _, _, err := ssh.ParseAuthorizedKey(keyLine)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.path(knownHostsFile), err)
			}
			return key, nil
		}
	}
	return nil, nil
}

// pinned returns the pinned key of the server and the algorithms for it.
func (f Files) pinned(host string, port int) (ssh.PublicKey, []string, error) {
	key, err := f.PinnedKey(host, port)
	if err != nil {
		return nil, nil, err
	}
	if key == nil {
		return nil, nil, fmt.Errorf("no host key is pinned for %s", knownHost(host, port))
	}
	for _, t := range hostKeyTypes {
		if t.keyType == key.Type() {
			return key, t.algorithms, nil
		}
	}
	return nil, nil, fmt.Errorf("host key of type %s is not supported", key.Type())
}

// ResticArgs returns the options that make restic connect to t through program, which
// is Rootcellar itself, with up to so many connections.
func (f Files) ResticArgs(program string, t config.Target, connections int) ([]string, error) {
	command := []string{filepath.ToSlash(program), LinkCommand,
		"--dir", filepath.ToSlash(f.path("")), "--log", filepath.ToSlash(f.LogPath()),
		"--host", strings.ToLower(t.Host), "--port", strconv.Itoa(t.Port), "--user", t.User,
		"--connections", strconv.Itoa(max(connections, 1))}
	if f.Traffic != "" {
		command = append(command, "--traffic", filepath.ToSlash(f.Traffic))
	}
	for i, arg := range command {
		if unquotable(arg) || strings.HasSuffix(arg, `\`) {
			return nil, fmt.Errorf("%q must not hold a double quote or control characters, or end with a backslash", arg)
		}
		command[i] = `"` + arg + `"`
	}
	// restic reads the value of -o as CSV, and then splits it like a shell does.
	var b strings.Builder
	w := csv.NewWriter(&b)
	// Writing to a strings.Builder cannot fail.
	w.Write([]string{"sftp.command=" + strings.Join(command, " ")})
	w.Flush()
	return []string{"-o", strings.TrimSuffix(b.String(), "\n")}, nil
}

// LogPath returns the file that connections write their messages to, for restic.Runner.
func (f Files) LogPath() string {
	name := logFile
	if f.Tag != "" {
		name = "ssh-" + f.Tag + ".log"
	}
	if f.LogDir != "" {
		return Files{Dir: f.LogDir}.path(name)
	}
	return f.path(name)
}

// RemoveTagged removes the files that only this Tag uses.
func (f Files) RemoveTagged() {
	if f.Tag != "" {
		os.Remove(f.LogPath())
	}
}

// RepoURL returns the restic repository for t. A path on an SFTP server stays
// relative or absolute as it is.
func RepoURL(t config.Target) string {
	if t.IsLocal() {
		return t.Path
	} else if t.IsBucket() {
		return t.BucketURL()
	}
	return "sftp:" + hostAlias + ":" + t.Path
}

// path returns the absolute path of the file name in Dir, with Dir itself if name is empty.
func (f Files) path(name string) string {
	path := filepath.Join(f.Dir, name)
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// write replaces the file name in Dir with one that only we can read.
func (f Files) write(name string, data []byte) error {
	return atomicfile.Write(f.path(name), data, atomicfile.UserOnly)
}

// knownHost is how known_hosts names a server: host, or [host]:port.
func knownHost(host string, port int) string {
	return knownhosts.Normalize(net.JoinHostPort(strings.ToLower(host), strconv.Itoa(port)))
}

func publicLine(key ssh.PublicKey) string {
	return string(bytes.TrimSpace(ssh.MarshalAuthorizedKey(key)))
}
