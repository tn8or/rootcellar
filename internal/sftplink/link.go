// SPDX-License-Identifier: MPL-2.0

// Package sftplink is the program that restic starts in place of ssh. restic speaks
// SFTP with it over stdin and stdout, and it spreads the files over several SSH
// connections, as one connection does not fill a fast line. The ssh of Windows is also
// much slower than this.
package sftplink

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/progress"
	"github.com/tn8or/rootcellar/internal/sshconf"
)

// failed is the exit code of ssh when there is no connection or it was lost. restic
// tells it, and internal/restic looks for it.
const failed = 255

// Variables, so that tests need not wait.
var (
	connectTimeout = 30 * time.Second
	aliveInterval  = 30 * time.Second
	aliveTimeout   = 2 * time.Minute
)

const trafficEvery = 2 * time.Second

// Main runs the program with the arguments that follow sshconf.LinkCommand.
func Main(args []string, in io.Reader, out io.Writer) (exitCode int) {
	s := server{bytes: new(atomic.Int64)}
	flags := flag.NewFlagSet(sshconf.LinkCommand, flag.ContinueOnError)
	flags.StringVar(&s.files.Dir, "dir", "", "")
	flags.StringVar(&s.host, "host", "", "")
	flags.StringVar(&s.user, "user", "", "")
	flags.IntVar(&s.port, "port", 22, "")
	logPath := flags.String("log", "", "")
	trafficPath := flags.String("traffic", "", "")
	connections := flags.Int("connections", 1, "")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	log, err := os.OpenFile(*logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return failed
	}
	defer log.Close()
	m := &mux{dial: s.dial, max: *connections, out: out, log: log}
	if *trafficPath != "" {
		w := &progress.TrafficWriter{Path: *trafficPath}
		go func() {
			for ; ; time.Sleep(trafficEvery) {
				if n := m.connections(); n > 0 {
					w.Update(time.Now(), s.bytes.Load(), n)
				}
			}
		}()
	}
	if err := m.run(in); err != nil {
		fmt.Fprintln(log, err)
		return failed
	}
	return 0
}

type server struct {
	files sshconf.Files
	host  string
	port  int
	user  string
	bytes *atomic.Int64 // both ways, over all connections
}

// countedConn adds what is sent and received to bytes.
type countedConn struct {
	net.Conn
	bytes *atomic.Int64
}

func (c countedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.bytes.Add(int64(n))
	return n, err
}

func (c countedConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.bytes.Add(int64(n))
	return n, err
}

// dial makes a connection. The texts of its errors are known to internal/restic.
func (s server) dial() (*link, error) {
	signer, hostKey, algorithms, err := s.files.Credentials(s.host, s.port)
	if err != nil {
		return nil, err
	}
	address := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("could not connect to %s: %w", address, err)
	}
	if tcp, ok := conn.(*net.TCPConn); ok && runtime.GOOS == "windows" {
		// Windows may otherwise hold back data until the server has confirmed the first
		// 64 kB. Other systems adjust this by themselves, but not once it is set.
		tcp.SetWriteBuffer(4 << 20)
	}
	conn.SetDeadline(time.Now().Add(connectTimeout))
	l, err := s.open(countedConn{conn, s.bytes}, address, signer, hostKey, algorithms)
	if err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return l, nil
}

var errHostKey = errors.New("Host key verification failed")

func (s server) open(conn net.Conn, address string, signer ssh.Signer, hostKey ssh.PublicKey, algorithms []string) (*link, error) {
	c, channels, requests, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User:              s.user,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyAlgorithms: algorithms,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if string(key.Marshal()) != string(hostKey.Marshal()) {
				return errHostKey
			}
			return nil
		},
	})
	switch {
	case err == nil:
	case errors.Is(err, errHostKey):
		return nil, errHostKey
	case strings.Contains(err.Error(), "no common algorithm for host key"):
		return nil, fmt.Errorf("no matching host key type found: %w", err)
	case strings.Contains(err.Error(), "unable to authenticate"):
		return nil, fmt.Errorf("%s@%s: Permission denied (publickey): %w", s.user, s.host, err)
	default:
		return nil, fmt.Errorf("connection lost during login to %s: %w", address, err)
	}
	client := ssh.NewClient(c, channels, requests)
	session, err := client.NewSession()
	if err != nil {
		return nil, fmt.Errorf("connection lost: no session: %w", err)
	}
	in, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := session.RequestSubsystem("sftp"); err != nil {
		if strings.Contains(err.Error(), "subsystem request failed") {
			return nil, errors.New("the server does not offer SFTP")
		}
		return nil, fmt.Errorf("connection lost: %w", err)
	}
	go keepAlive(client)
	return newLink(in, out, client), nil
}

// keepAlive closes a connection that the other end no longer answers on.
func keepAlive(client *ssh.Client) {
	for {
		time.Sleep(aliveInterval)
		timer := time.AfterFunc(aliveTimeout, func() { client.Close() })
		_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
		timer.Stop()
		if err != nil {
			return
		}
	}
}
