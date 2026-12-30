// Measures uploads over SFTP with a delay added: the system's ssh against a client in Go.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func serve(l net.Listener, conf *ssh.ServerConfig) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			sc, chans, reqs, err := ssh.NewServerConn(c, conf)
			if err != nil {
				log.Print(err)
				return
			}
			defer sc.Close()
			go ssh.DiscardRequests(reqs)
			for nc := range chans {
				ch, rs, err := nc.Accept()
				must(err)
				go func() {
					for r := range rs {
						r.Reply(r.Type == "subsystem", nil)
						if r.Type == "subsystem" {
							go func() {
								s := sftp.NewRequestServer(ch, sink())
								s.Serve()
								ch.Close()
							}()
						}
					}
				}()
			}
		}()
	}
}

type null struct{}

func (null) WriteAt(b []byte, _ int64) (int, error)        { return len(b), nil }
func (null) Filewrite(*sftp.Request) (io.WriterAt, error)  { return null{}, nil }
func (null) Fileread(*sftp.Request) (io.ReaderAt, error)   { return nil, os.ErrInvalid }
func (null) Filecmd(*sftp.Request) error                   { return nil }
func (null) Filelist(*sftp.Request) (sftp.ListerAt, error) { return nil, os.ErrInvalid }
func sink() sftp.Handlers                                  { return sftp.Handlers{null{}, null{}, null{}, null{}} }

type piece struct {
	at time.Time
	b  []byte
}

func pipe(dst, src net.Conn, delay time.Duration) {
	q := make(chan piece, 1<<16)
	go func() {
		defer close(q)
		for {
			b := make([]byte, 64<<10)
			n, err := src.Read(b)
			if n > 0 {
				q <- piece{time.Now().Add(delay), b[:n]}
			}
			if err != nil {
				return
			}
		}
	}()
	for p := range q {
		if d := time.Until(p.at); d > 0 {
			time.Sleep(d)
		}
		if _, err := dst.Write(p.b); err != nil {
			break
		}
	}
	dst.Close()
}

func proxy(to string, rtt time.Duration) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", to)
			must(err)
			go pipe(b, a, rtt/2)
			go pipe(a, b, rtt/2)
		}
	}()
	return l.Addr().String()
}

func upload(clients []*sftp.Client, files int, dur time.Duration) float64 {
	noise := make([]byte, 16<<20) // as a pack of restic
	rand.Read(noise)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var sent int64
	start := time.Now()
	for i := range files {
		wg.Go(func() {
			c := clients[i%len(clients)]
			for n := 0; time.Since(start) < dur; n++ {
				f, err := c.Create(fmt.Sprintf("/f%d-%d", i, n))
				must(err)
				k, err := f.ReadFromWithConcurrency(&reader{b: noise}, 0)
				must(err)
				must(f.Close())
				mu.Lock()
				sent += k
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return float64(sent) / 1e6 / time.Since(start).Seconds()
}

type reader struct{ b []byte }

func (r *reader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}

func main() {
	log.SetFlags(0)
	dir, err := os.MkdirTemp("", "speed")
	must(err)
	_, hk, _ := ed25519.GenerateKey(rand.Reader)
	hs, err := ssh.NewSignerFromKey(hk)
	must(err)
	_, ck, _ := ed25519.GenerateKey(rand.Reader)
	cs, _ := ssh.NewSignerFromKey(ck)
	pb, err := ssh.MarshalPrivateKey(ck, "")
	must(err)
	key := filepath.Join(dir, "key")
	must(os.WriteFile(key, pem.EncodeToMemory(pb), 0o600))
	if runtime.GOOS == "windows" {
		u := os.Getenv("USERNAME")
		out, err := exec.Command("icacls", key, "/inheritance:r", "/grant:r", u+":F").CombinedOutput()
		if err != nil {
			log.Fatalf("%s", out)
		}
	}
	conf := &ssh.ServerConfig{PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }}
	conf.AddHostKey(hs)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(err)
	go serve(l, conf)

	opts := []sftp.ClientOption{sftp.UseConcurrentWrites(true), sftp.MaxConcurrentRequestsPerFile(128)} // as restic
	const files = 8
	v, _ := exec.Command("ssh", "-V").CombinedOutput()
	log.Printf("%s: %s", runtime.GOOS, v)
	for _, ms := range []int{0, 20, 40} {
		addr := proxy(l.Addr().String(), time.Duration(ms)*time.Millisecond)
		host, port, _ := net.SplitHostPort(addr)
		for _, n := range []int{1, 4} {
			var cl []*sftp.Client
			var stop []func()
			for range n {
				cmd := exec.Command("ssh", "-i", key, "-o", "StrictHostKeyChecking=no", "-o", "UserKnownHostsFile="+filepath.Join(dir, "kh"), "-o", "BatchMode=yes", "-p", port, "u@"+host, "-s", "sftp")
				cmd.Stderr = nil
				w, _ := cmd.StdinPipe()
				r, _ := cmd.StdoutPipe()
				must(cmd.Start())
				c, err := sftp.NewClientPipe(r, w, opts...)
				must(err)
				cl = append(cl, c)
				stop = append(stop, func() { cmd.Process.Kill() })
			}
			log.Printf("%2d ms, system ssh, %d connections: %6.1f MB/s", ms, n, upload(cl, files, 10*time.Second))
			for _, f := range stop {
				f()
			}
			cl = nil
			for range n {
				sc, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{User: "u", Auth: []ssh.AuthMethod{ssh.PublicKeys(cs)}, HostKeyCallback: ssh.InsecureIgnoreHostKey()})
				must(err)
				c, err := sftp.NewClient(sc, opts...)
				must(err)
				cl = append(cl, c)
			}
			log.Printf("%2d ms, Go client,  %d connections: %6.1f MB/s", ms, n, upload(cl, files, 10*time.Second))
			for _, c := range cl {
				c.Close()
			}
		}
	}
}
