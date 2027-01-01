// SPDX-License-Identifier: MPL-2.0

package sftplink

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeServer opens every file, and gives its own number as what is read.
func fakeServer(c net.Conn, number uint32) {
	for {
		p, err := readPacket(c)
		if err != nil {
			return
		}
		answer := append([]byte{typeStatus}, p[1:5]...)
		switch p[0] {
		case typeInit:
			answer = []byte{typeVersion, 0, 0, 0, 3}
		case typeOpen:
			answer[0] = typeHandle
			answer = appendString(answer, "h")
		case typeRead:
			if handle, _, ok := takeString(p[5:]); ok && string(handle) == "h" {
				answer = binary.BigEndian.AppendUint32(answer, number)
			}
		}
		if writePacket(c, answer) != nil {
			return
		}
	}
}

// The setting has no upper limit, so the server may give far fewer connections than
// asked for. All it gives are used, and it is asked for more only once in a while.
func TestServerGivesFewerConnections(t *testing.T) {
	const given = 300 // more than fit in one byte
	synctest.Test(t, func(t *testing.T) {
		var dials atomic.Int64
		log := new(bytes.Buffer)
		toMux, in := io.Pipe()
		out, fromMux := io.Pipe()
		m := &mux{max: 100_000, out: fromMux, log: log, dial: func() (*link, error) {
			n := dials.Add(1)
			if n > given {
				return nil, errors.New("too many connections")
			}
			here, there := net.Pipe()
			go fakeServer(there, uint32(n))
			return newLink(here, here, here), nil
		}}
		done := make(chan error, 1)
		go func() { done <- m.run(toMux) }()
		ask := func(p []byte) []byte {
			t.Helper()
			if err := writePacket(in, p); err != nil {
				t.Fatal(err)
			}
			answer, err := readPacket(out)
			if err != nil {
				t.Fatal(err)
			}
			synctest.Wait() // for another connection
			return answer
		}
		ask([]byte{typeInit, 0, 0, 0, 3})
		var handles [][]byte
		open := func(files int) {
			t.Helper()
			for range files {
				p := ask(append([]byte{typeOpen}, "1234"...))
				handle, _, ok := takeString(p[5:])
				if p[0] != typeHandle || !ok {
					t.Fatalf("answer %q", p)
				}
				handles = append(handles, handle)
			}
		}
		open(2 * given)
		if got := m.connections(); got != given || dials.Load() != given+1 {
			t.Errorf("%d connections after %d attempts", got, dials.Load())
		}
		time.Sleep(redialDelay)
		open(2 * given)
		if got := dials.Load(); got != given+2 {
			t.Errorf("%d attempts after %v, want 1 more", got, redialDelay)
		}
		seen := map[uint32]bool{}
		for _, handle := range handles {
			p := ask(appendString(append([]byte{typeRead}, "1234"...), string(handle)))
			seen[binary.BigEndian.Uint32(p[5:])] = true
		}
		if len(seen) != given {
			t.Errorf("the files are on %d connections", len(seen))
		}
		in.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if want := "300 connections, as another failed: too many connections"; strings.Count(log.String(), want) != 2 {
			t.Errorf("the log does not say %q twice", want)
		}
	})
}
