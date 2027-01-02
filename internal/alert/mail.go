// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
)

const (
	tlsPort     = 465 // TLS from the start; every other port must have STARTTLS
	defaultPort = 587

	longestSubject = 200 // characters
)

// ErrLogin means that the mail server does not accept the user and the password.
var ErrLogin = errors.New("the mail server rejects the login")

// SMTP sends mail through a server, and only over TLS with a valid certificate.
type SMTP struct {
	Cfg      config.Alert
	Password func() (string, error) // not called if Cfg has no user

	// For the tests only, as a server that is not on the internet has no valid
	// certificate. nil means the certificates of the system and an ordinary dialer.
	roots *x509.CertPool
	dial  func(ctx context.Context, network, address string) (net.Conn, error)
}

// Send sends one mail. It gives up when ctx ends.
func (s SMTP) Send(ctx context.Context, subject, body string) error {
	to, err := mail.ParseAddress(s.Cfg.MailTo)
	if err != nil {
		return fmt.Errorf("mail_to: %w", err)
	}
	from := to
	if s.Cfg.MailFrom != "" {
		if from, err = mail.ParseAddress(s.Cfg.MailFrom); err != nil {
			return fmt.Errorf("mail_from: %w", err)
		}
	}
	var password string
	if s.Cfg.SMTPUser != "" {
		if password, err = s.Password(); err != nil {
			return fmt.Errorf("the mail password: %w", err)
		} else if password == "" {
			return errors.New("the mail password is empty")
		}
	}

	err = s.deliver(ctx, password, from.Address, to.Address, message(from, to, subject, body))
	if err != nil && ctx.Err() != nil {
		// The connection was closed, which is not what went wrong.
		return fmt.Errorf("%s: %w", s.Cfg.SMTPHost, ctx.Err())
	}
	return err
}

func (s SMTP) deliver(ctx context.Context, password, from, to string, msg []byte) error {
	host, port := s.Cfg.SMTPHost, cmp.Or(s.Cfg.SMTPPort, defaultPort)
	dial := s.dial
	if dial == nil {
		dial = new(net.Dialer).DialContext
	}
	tcp, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return err
	}
	defer tcp.Close()
	defer context.AfterFunc(ctx, func() { tcp.Close() })()

	conn := tcp
	tlsConfig := &tls.Config{ServerName: host, RootCAs: s.roots}
	if port == tlsPort {
		conn = tls.Client(conn, tlsConfig)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	// The client calls itself localhost, so the server does not learn our name.
	if port != tlsPort {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%s does not offer STARTTLS on port %d, so nothing was sent", host, port)
		}
		if err := c.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if password != "" {
		if err := login(c, host, s.Cfg.SMTPUser, password); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	// The server has accepted the mail, so an error now must not send it again.
	c.Quit()
	return nil
}

func login(c *smtp.Client, host, user, password string) error {
	if _, methods := c.Extension("AUTH"); !strings.Contains(" "+methods+" ", " PLAIN ") {
		return fmt.Errorf("%s does not offer login with a password (AUTH PLAIN)", host)
	}
	err := c.Auth(smtp.PlainAuth("", user, password, host))
	if err == nil {
		return nil
	}
	// Some servers repeat the command that they reject.
	sent := base64.StdEncoding.EncodeToString([]byte("\x00" + user + "\x00" + password))
	return fmt.Errorf("%w: %s", ErrLogin, strings.NewReplacer(sent, "***", password, "***").Replace(err.Error()))
}

// message returns a mail with its header. It holds nothing about this computer but
// what is in the subject and body.
func message(from, to *mail.Address, subject, body string) []byte {
	// Text that looks encoded would be decoded by the reader.
	subject = strings.ReplaceAll(truncate(clean(subject), longestSubject), "=?", "= ?")
	subject = mime.QEncoding.Encode("utf-8", subject)
	subject = strings.ReplaceAll(subject, "?= =?", "?=\r\n =?") // a line is at most 998 bytes
	_, domain, _ := strings.Cut(from.Address, "@")

	var b bytes.Buffer
	for _, field := range [][2]string{
		{"From", from.String()},
		{"To", to.String()},
		{"Subject", subject},
		{"Date", time.Now().UTC().Format(time.RFC1123Z)},
		{"Message-ID", "<" + rand.Text() + "@" + domain + ">"},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=utf-8"},
		{"Content-Transfer-Encoding", "quoted-printable"},
		{"Auto-Submitted", "auto-generated"}, // so that nobody's holiday reply answers it
	} {
		b.WriteString(field[0] + ": " + field[1] + "\r\n")
	}
	b.WriteString("\r\n")
	w := quotedprintable.NewWriter(&b) // writes every line break as CRLF
	w.Write([]byte(body))              // never fails, as a Buffer does not
	w.Close()
	return b.Bytes()
}
