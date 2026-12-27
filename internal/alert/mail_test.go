// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/secrets"
)

const password = "correct horse"

// server is an SMTP server for one connection.
type server struct {
	implicitTLS bool // from the start, as on port 465
	noStartTLS  bool
	noAuth      bool
	rejectAuth  bool
	rejectQuit  bool
	hang        bool // says nothing

	roots    *x509.CertPool
	cert     tls.Certificate
	listener net.Listener
	done     chan struct{} // closed when the connection has ended

	mu       sync.Mutex
	dialed   string
	plain    bytes.Buffer // what arrived without encryption
	commands []string     // what arrived with encryption
	data     string
}

func (s *server) start(t *testing.T) *server {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"mail.example.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	s.cert = tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	s.roots = x509.NewCertPool()
	s.roots.AddCert(cert)
	if s.listener, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.listener.Close() })
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		s.serve(conn)
	}()
	return s
}

func (s *server) serve(conn net.Conn) {
	encrypted := s.implicitTLS
	if encrypted {
		conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}})
	}
	if s.hang {
		io.Copy(io.Discard, conn)
		return
	}
	r := bufio.NewReader(conn)
	reply := func(text string) { io.WriteString(conn, text+"\r\n") }
	reply("220 mail.example.com ready")
	for {
		line, err := r.ReadString('\n')
		s.mu.Lock()
		if encrypted {
			s.commands = append(s.commands, strings.TrimRight(line, "\r\n"))
		} else {
			s.plain.WriteString(line)
		}
		s.mu.Unlock()
		if err != nil {
			return
		}
		verb, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch strings.ToUpper(verb) {
		case "EHLO":
			text := "250-mail.example.com\r\n"
			if !encrypted && !s.noStartTLS {
				text += "250-STARTTLS\r\n"
			}
			if !s.noAuth { // also without encryption, to tempt the client
				text += "250-AUTH LOGIN PLAIN\r\n"
			}
			reply(text + "250 8BITMIME")
		case "STARTTLS":
			reply("220 go ahead")
			conn = tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{s.cert}})
			r, encrypted = bufio.NewReader(conn), true
		case "AUTH":
			if s.rejectAuth {
				reply("535 no: " + strings.TrimSpace(line) + " " + password)
			} else {
				reply("235 ok")
			}
		case "DATA":
			reply("354 go ahead")
			var data strings.Builder
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if line == ".\r\n" {
					break
				}
				data.WriteString(strings.TrimPrefix(line, "."))
			}
			s.mu.Lock()
			s.data = data.String()
			s.mu.Unlock()
			reply("250 accepted")
		case "QUIT":
			if !s.rejectQuit {
				reply("221 bye")
			}
			return
		default:
			reply("250 ok")
		}
	}
}

// client returns an SMTP that reaches the server under its name, on any port.
func (s *server) client(cfg config.Alert) SMTP {
	return SMTP{
		Cfg:      cfg,
		Password: func() (string, error) { return password, nil },
		roots:    s.roots,
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			s.mu.Lock()
			s.dialed = address
			s.mu.Unlock()
			return new(net.Dialer).DialContext(ctx, network, s.listener.Addr().String())
		},
	}
}

// wait waits until the connection has ended, so that the fields can be read.
func (s *server) wait() {
	s.listener.Close()
	<-s.done
}

func alertConfig(port int, user string) config.Alert {
	return config.Alert{MailTo: "me@example.com", MailFrom: "Kælder <backup@example.com>", SMTPHost: "mail.example.com",
		SMTPPort: port, SMTPUser: user}
}

func TestSMTP(t *testing.T) {
	login := "AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00user\x00"+password))
	for name, tc := range map[string]struct {
		server *server
		port   int
		user   string
		dialed string
		plain  string
		login  string
	}{
		"465":               {&server{implicitTLS: true}, 465, "user", "mail.example.com:465", "", login},
		"587":               {&server{}, 587, "user", "mail.example.com:587", "EHLO localhost\r\nSTARTTLS\r\n", login},
		"default port":      {&server{}, 0, "user", "mail.example.com:587", "EHLO localhost\r\nSTARTTLS\r\n", login},
		"25":                {&server{}, 25, "user", "mail.example.com:25", "EHLO localhost\r\nSTARTTLS\r\n", login},
		"no user":           {&server{noAuth: true}, 587, "", "mail.example.com:587", "EHLO localhost\r\nSTARTTLS\r\n", ""},
		"no user, 465":      {&server{implicitTLS: true}, 465, "", "mail.example.com:465", "", ""},
		"QUIT not answered": {&server{rejectQuit: true}, 587, "user", "mail.example.com:587", "EHLO localhost\r\nSTARTTLS\r\n", login},
	} {
		t.Run(name, func(t *testing.T) {
			s := tc.server.start(t)
			c := s.client(alertConfig(tc.port, tc.user))
			if tc.user == "" {
				c.Password = func() (string, error) { return "", errors.New("must not be asked for") }
			}
			if err := c.Send(t.Context(), "Hello", "One\n.Two\n"); err != nil {
				t.Fatal(err)
			}
			s.wait()
			if s.dialed != tc.dialed {
				t.Errorf("dialed %s, want %s", s.dialed, tc.dialed)
			}
			if got := s.plain.String(); got != tc.plain {
				t.Errorf("without encryption: %q, want %q", got, tc.plain)
			}
			commands := strings.Join(s.commands, "\n")
			if strings.Contains(commands, "AUTH") != (tc.login != "") || !strings.Contains(commands, tc.login) {
				t.Errorf("commands %q", commands)
			}
			if !strings.Contains(commands, "MAIL FROM:<backup@example.com>") || !strings.Contains(commands, "RCPT TO:<me@example.com>") {
				t.Errorf("commands %q", commands)
			}
			if !strings.HasSuffix(s.data, "\r\n\r\nOne\r\n.Two\r\n") {
				t.Errorf("data %q", s.data)
			}
		})
	}
}

func TestSMTPRefuses(t *testing.T) {
	keep := func(*SMTP) {}
	for name, tc := range map[string]struct {
		server *server
		port   int
		change func(*SMTP)
		want   string
	}{
		"no STARTTLS":           {&server{noStartTLS: true}, 587, keep, "STARTTLS"},
		"no STARTTLS, no login": {&server{noStartTLS: true}, 587, func(c *SMTP) { c.Cfg.SMTPUser = "" }, "STARTTLS"},
		"unknown certificate":   {&server{}, 587, func(c *SMTP) { c.roots = x509.NewCertPool() }, "certificate"},
		"unknown, 465":          {&server{implicitTLS: true}, 465, func(c *SMTP) { c.roots = x509.NewCertPool() }, "certificate"},
		"other name":            {&server{}, 587, func(c *SMTP) { c.Cfg.SMTPHost = "other.example.com" }, "certificate"},
		"other name, 465":       {&server{implicitTLS: true}, 465, func(c *SMTP) { c.Cfg.SMTPHost = "other.example.com" }, "certificate"},
		"no AUTH":               {&server{noAuth: true}, 587, keep, "login"},
		"wrong password":        {&server{rejectAuth: true}, 587, keep, "535"},
		"no password": {&server{}, 587, func(c *SMTP) {
			c.Password = func() (string, error) { return "", secrets.ErrNotFound }
		}, "not stored"},
		"empty password": {&server{}, 587, func(c *SMTP) { c.Password = func() (string, error) { return "", nil } }, "empty"},
		"bad recipient":  {&server{}, 587, func(c *SMTP) { c.Cfg.MailTo = "me@example.com\r\nBcc: x@example.com" }, "mail_to"},
		"bad sender":     {&server{}, 587, func(c *SMTP) { c.Cfg.MailFrom = "nobody" }, "mail_from"},
	} {
		t.Run(name, func(t *testing.T) {
			s := tc.server.start(t)
			c := s.client(alertConfig(tc.port, "user"))
			tc.change(&c)
			err := c.Send(t.Context(), "Hello", "secret text")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
			s.wait()
			encoded := base64.StdEncoding.EncodeToString([]byte("\x00user\x00" + password))
			if err != nil && (strings.Contains(err.Error(), password) || strings.Contains(err.Error(), encoded)) {
				t.Errorf("the password is in %q", err)
			}
			if plain := s.plain.String(); strings.Contains(plain, "AUTH") || strings.Contains(plain, "MAIL") {
				t.Errorf("without encryption: %q", plain)
			}
			if commands := strings.Join(s.commands, "\n"); strings.Contains(commands, "MAIL") || s.data != "" {
				t.Errorf("commands %q, data %q", commands, s.data)
			}
		})
	}
}

func TestSMTPStopsWithContext(t *testing.T) {
	for _, implicit := range []bool{false, true} {
		s := (&server{hang: true, implicitTLS: implicit}).start(t)
		port := 587
		if implicit {
			port = 465
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		began := time.Now()
		err := s.client(alertConfig(port, "user")).Send(ctx, "Hello", "text")
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 5*time.Second {
			t.Errorf("error %v after %v", err, time.Since(began))
		}
		s.wait()
	}
}

func TestMessage(t *testing.T) {
	hostName, _ := os.Hostname()
	for name, subject := range map[string]string{
		"plain":        "Rootcellar on laptop: the folder is missing",
		"letters":      `Rootcellar on køkken: the folder "/Blåbær 🫐👨‍👩‍👧" is missing`,
		"long letters": strings.Repeat("æøå 🫐", 30),
	} {
		t.Run(name, func(t *testing.T) {
			s := (&server{}).start(t)
			cfg := alertConfig(587, "")
			cfg.MailFrom = ""
			body := "Blåbær 🫐\n\n.dot\n" + strings.Repeat("a long line æ ", 200) + "\nlast\n"
			if err := s.client(cfg).Send(t.Context(), subject, body); err != nil {
				t.Fatal(err)
			}
			s.wait()
			for line := range strings.Lines(s.data) {
				if !strings.HasSuffix(line, "\r\n") || strings.Count(line, "\r") != 1 || len(line) > 100 {
					t.Errorf("line %q", line)
				}
				if strings.ContainsFunc(line, func(r rune) bool { return r > '~' }) {
					t.Errorf("not encoded: %q", line)
				}
			}
			m, err := mail.ReadMessage(strings.NewReader(s.data))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject")); got != subject || err != nil {
				t.Errorf("subject %q, %v", got, err)
			}
			got, err := io.ReadAll(quotedprintable.NewReader(m.Body))
			if string(got) != strings.ReplaceAll(body, "\n", "\r\n") || err != nil {
				t.Errorf("body %q, %v", got, err)
			}
			if m.Header.Get("From") != "<me@example.com>" || m.Header.Get("To") != "<me@example.com>" {
				t.Errorf("header %q", m.Header)
			}
			if kind := m.Header.Get("Content-Type"); kind != "text/plain; charset=utf-8" {
				t.Errorf("type %q", kind)
			}
			if at, err := m.Header.Date(); err != nil || time.Since(at).Abs() > time.Minute || !strings.HasSuffix(m.Header.Get("Date"), "+0000") {
				t.Errorf("date %q, %v", m.Header.Get("Date"), err)
			}
			id := m.Header.Get("Message-ID")
			if !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@example.com>") || len(id) < 30 {
				t.Errorf("message ID %q", id)
			}
			if hostName != "" && hostName != "localhost" && strings.Contains(strings.ToLower(id+s.plain.String()), strings.ToLower(hostName)+".") {
				t.Errorf("the host name is in %q or %q", id, s.plain.String())
			}
		})
	}
}

func TestSubjectCannotAddHeaders(t *testing.T) {
	s := (&server{}).start(t)
	subject := "a\r\nBcc: x@example.com\r\n\r\nbody =?utf-8?q?=0D=0ABcc:_y?= " + strings.Repeat("x", 5000)
	if err := s.client(alertConfig(587, "")).Send(t.Context(), subject, "text\n"); err != nil {
		t.Fatal(err)
	}
	s.wait()
	m, err := mail.ReadMessage(strings.NewReader(s.data))
	if err != nil {
		t.Fatal(err)
	}
	if m.Header.Get("Bcc") != "" || len(m.Header) != 9 {
		t.Errorf("header %q", m.Header)
	}
	got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil || strings.ContainsAny(got, "\r\n") || len(got) > 300 {
		t.Errorf("subject %q, %v", got, err)
	}
}
