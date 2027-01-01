// SPDX-License-Identifier: MPL-2.0

package sftplink

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

// The packets of SFTP version 3 that matter here. Each is its length, its type and,
// except for the first two, an ID that the answer repeats.
const (
	typeInit     = 1
	typeVersion  = 2
	typeOpen     = 3
	typeClose    = 4
	typeRead     = 5
	typeWrite    = 6
	typeFstat    = 8
	typeFsetstat = 10
	typeOpendir  = 11
	typeReaddir  = 12
	typeStatus   = 101
	typeHandle   = 102

	statusConnectionLost = 7
)

// maxPacket is far above what restic and servers send.
const maxPacket = 4 << 20

// extensions are those that name files by path. Others may name a file by its handle,
// which would have to be translated.
var extensions = map[string]bool{"posix-rename@openssh.com": true, "statvfs@openssh.com": true, "hardlink@openssh.com": true}

// redialDelay is how long after a failure another connection is tried. A server may
// allow only a few.
const redialDelay = 5 * time.Minute

// readPacket returns a packet without its length.
func readPacket(r io.Reader) ([]byte, error) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n < 5 || n > maxPacket {
		return nil, fmt.Errorf("SFTP packet of %d bytes", n)
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(r, p); err != nil {
		return nil, fmt.Errorf("SFTP packet cut off: %w", err)
	}
	return p, nil
}

// writePacket writes the parts of one packet.
func writePacket(w io.Writer, parts ...[]byte) error {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	b := binary.BigEndian.AppendUint32(make([]byte, 0, 4+n), uint32(n))
	for _, p := range parts {
		b = append(b, p...)
	}
	_, err := w.Write(b)
	return err
}

func appendString(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...)
}

// takeString returns the string at the start of b and what follows it.
func takeString(b []byte) (s, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := binary.BigEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}

func status(id []byte, code uint32, text string) []byte {
	p := append([]byte{typeStatus}, id...)
	p = binary.BigEndian.AppendUint32(p, code)
	return appendString(appendString(p, text), "")
}

// link is one connection. What is sent waits in a queue, so that a slow connection does
// not hold up the others. restic limits how much it has under way, and so the queue.
type link struct {
	in     io.Writer
	out    *bufio.Reader
	closer io.Closer

	mu     sync.Mutex
	more   *sync.Cond
	queue  [][]byte
	closed bool

	// Guarded by mux.mu.
	number int
	files  int              // open, or about to be
	asked  map[[4]byte]byte // the types of requests without an answer
	lost   bool
}

func newLink(in io.Writer, out io.Reader, closer io.Closer) *link {
	l := &link{in: in, out: bufio.NewReaderSize(out, 256<<10), closer: closer, asked: make(map[[4]byte]byte)}
	l.more = sync.NewCond(&l.mu)
	return l
}

func (l *link) send(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queue = append(l.queue, p)
	l.more.Signal()
}

// write sends the queue until the link is closed.
func (l *link) write() {
	w := bufio.NewWriterSize(l.in, 256<<10)
	for {
		l.mu.Lock()
		for len(l.queue) == 0 && !l.closed {
			l.more.Wait()
		}
		queue := l.queue
		l.queue = nil
		closed := l.closed
		l.mu.Unlock()
		if closed {
			return
		}
		for i, p := range queue {
			if writePacket(w, p) != nil {
				l.close() // the reader tells
				return
			}
			queue[i] = nil
		}
		if w.Flush() != nil {
			l.close()
			return
		}
	}
}

func (l *link) close() {
	l.mu.Lock()
	l.closed = true
	l.more.Signal()
	l.mu.Unlock()
	l.closer.Close()
}

// greet starts SFTP on the link and returns the server's answer.
func (l *link) greet(hello []byte) (version []byte, err error) {
	if err := writePacket(l.in, hello); err != nil {
		return nil, err
	}
	p, err := readPacket(l.out)
	if err == nil && p[0] != typeVersion {
		err = fmt.Errorf("the server starts SFTP with packet type %d", p[0])
	}
	return p, err
}

// mux needs dial, max, log and out.
type mux struct {
	dial  func() (*link, error)
	max   int
	log   io.Writer
	hello []byte
	lost  chan error // gets the reason when the last link is lost

	outMu sync.Mutex
	out   io.Writer

	mu       sync.Mutex
	links    []*link // a lost one keeps its place, as handles hold the number
	dialing  bool
	nextDial time.Time
}

// run serves the SFTP client on in and m.out until in ends. It opens up to m.max
// connections, each when all others have a file open.
func (m *mux) run(in io.Reader) error {
	first, err := m.dial()
	if err != nil {
		return err
	}
	defer first.close()
	r := bufio.NewReaderSize(in, 256<<10)
	hello, err := readPacket(r)
	if errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return err
	} else if hello[0] != typeInit {
		return fmt.Errorf("SFTP starts with packet type %d", hello[0])
	}
	version, err := first.greet(hello)
	if err != nil {
		return fmt.Errorf("connection lost: %w", err)
	}
	m.hello, m.lost = hello, make(chan error, 1)
	if err := writePacket(m.out, withoutHandles(version)); err != nil {
		return err
	}
	m.add(first)

	done := make(chan error, 1)
	go func() {
		for {
			p, err := readPacket(r)
			if errors.Is(err, io.EOF) {
				done <- nil
				return
			}
			if err == nil {
				err = m.request(p)
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	select {
	case err = <-done:
	case err = <-m.lost:
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.links {
		l.close()
	}
	return err
}

// withoutHandles removes the extensions that are not in extensions.
func withoutHandles(version []byte) []byte {
	if len(version) < 5 {
		return version
	}
	kept, rest := append([]byte(nil), version[:5]...), version[5:]
	for {
		name, after, ok := takeString(rest)
		if !ok {
			return kept
		}
		data, next, ok := takeString(after)
		if !ok {
			return kept
		}
		if extensions[string(name)] {
			kept = appendString(appendString(kept, string(name)), string(data))
		}
		rest = next
	}
}

func (m *mux) note(format string, args ...any) {
	fmt.Fprintf(m.log, restic.NotePrefix+time.Now().Format(time.DateTime)+" "+format+"\n", args...)
}

// add puts a greeted link to use.
func (m *mux) add(l *link) {
	m.mu.Lock()
	l.number = len(m.links)
	m.links = append(m.links, l)
	m.mu.Unlock()
	go l.write()
	go m.answers(l)
}

// request passes on a packet from the client.
func (m *mux) request(p []byte) error {
	id := [4]byte(p[1:5])
	switch p[0] {
	case typeClose, typeRead, typeWrite, typeFstat, typeFsetstat, typeReaddir:
		// A handle starts with the number of its link.
		handle, rest, ok := takeString(p[5:])
		if !ok || len(handle) < 2 {
			return errors.New("SFTP request without a handle")
		}
		m.mu.Lock()
		var l *link
		if n := int(binary.BigEndian.Uint16(handle)); n < len(m.links) && !m.links[n].lost {
			l = m.links[n]
			l.asked[id] = p[0]
		}
		m.mu.Unlock()
		if l == nil {
			return m.answer(status(id[:], statusConnectionLost, "connection lost"))
		}
		q := append(make([]byte, 0, len(p)), p[:5]...)
		q = appendString(q, string(handle[2:]))
		l.send(append(q, rest...))
		return nil
	}
	opens := p[0] == typeOpen || p[0] == typeOpendir
	m.mu.Lock()
	var l *link
	for _, other := range m.links {
		if !other.lost && (l == nil || other.files < l.files || other.files == l.files && len(other.asked) < len(l.asked)) {
			l = other
		}
	}
	if l != nil {
		if opens {
			if l.files > 0 {
				m.grow()
			}
			l.files++
		}
		l.asked[id] = p[0]
	}
	m.mu.Unlock()
	if l == nil {
		return m.answer(status(id[:], statusConnectionLost, "connection lost"))
	}
	l.send(p)
	return nil
}

// connections returns how many there are now.
func (m *mux) connections() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.alive()
}

// alive is connections for a caller that holds mu.
func (m *mux) alive() (n int) {
	for _, l := range m.links {
		if !l.lost {
			n++
		}
	}
	return n
}

// grow opens another connection in the background, if there may be more. The caller
// holds mu.
func (m *mux) grow() {
	alive := m.alive()
	// Handles have two bytes for the number.
	if m.dialing || alive >= m.max || len(m.links) > math.MaxUint16 || time.Now().Before(m.nextDial) {
		return
	}
	m.dialing = true
	go func() {
		l, err := m.dial()
		if err == nil {
			if _, err = l.greet(m.hello); err != nil {
				l.close()
			}
		}
		if err == nil {
			m.add(l)
			m.note("%d connections", alive+1)
		} else {
			m.note("%d connections, as another failed: %v", alive, err)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.dialing = false
		if err != nil {
			m.nextDial = time.Now().Add(redialDelay)
		}
	}()
}

func (m *mux) answer(parts ...[]byte) error {
	m.outMu.Lock()
	defer m.outMu.Unlock()
	return writePacket(m.out, parts...)
}

// answers passes on what the server sends on l, until l is lost.
func (m *mux) answers(l *link) {
	for {
		p, err := readPacket(l.out)
		if err != nil {
			m.drop(l, err)
			return
		}
		id := [4]byte(p[1:5])
		m.mu.Lock()
		asked, ok := l.asked[id]
		delete(l.asked, id)
		if asked == typeClose || (asked == typeOpen || asked == typeOpendir) && p[0] != typeHandle {
			l.files--
		}
		m.mu.Unlock()
		if !ok {
			m.drop(l, errors.New("SFTP answer to no request"))
			return
		}
		if p[0] == typeHandle {
			handle, _, ok := takeString(p[5:])
			if !ok {
				m.drop(l, errors.New("SFTP handle cut off"))
				return
			}
			p = appendString(p[:5:5], string(binary.BigEndian.AppendUint16(nil, uint16(l.number)))+string(handle))
		}
		if m.answer(p) != nil {
			return // the client is gone, so its requests end too
		}
	}
}

// drop gives up l. While there are other links, restic tries what failed again there.
func (m *mux) drop(l *link, err error) {
	l.close()
	m.mu.Lock()
	l.lost = true
	asked := l.asked
	l.asked = make(map[[4]byte]byte)
	alive := m.alive()
	m.nextDial = time.Now().Add(redialDelay)
	m.mu.Unlock()
	if alive == 0 {
		m.lost <- fmt.Errorf("connection lost: %w", err)
		return
	}
	m.note("%d connections, as one was lost: %v", alive, err)
	for id := range asked {
		m.answer(status(id[:], statusConnectionLost, "connection lost"))
	}
}
