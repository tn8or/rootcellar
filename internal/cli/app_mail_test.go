// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/secrets"
)

// kept is a secrets.Store in memory.
type kept map[string]string

func (k kept) Get(name string) (string, error) {
	if value, ok := k[name]; ok {
		return value, nil
	}
	return "", secrets.ErrNotFound
}
func (k kept) Set(name, value string) error { k[name] = value; return nil }
func (k kept) Delete(name string) error     { delete(k, name); return nil }

// post is a mail server. It notes the mails as they are sent, with the password.
type post struct {
	sent []string
	err  error
}

// mailApp is an App that may send mail and use secrets.
func (m *machine) mailApp(store secrets.Store, p *post) *App {
	a := m.app()
	a.program.Secrets = func(string, bool) secrets.Store { return store }
	a.program.Mail = func(cfg config.Alert, password func() (string, error)) alert.Mailer {
		return sender(func(subject string) error {
			with := ""
			if cfg.SMTPUser != "" {
				var err error
				if with, err = password(); err != nil {
					return err
				}
			}
			p.sent = append(p.sent, fmt.Sprintf("%s: %s %s %s:%d %s/%s", subject[strings.LastIndex(subject, ":")+2:], cfg.MailTo, cfg.MailFrom, cfg.SMTPHost, cfg.SMTPPort, cfg.SMTPUser, with))
			return p.err
		})
	}
	return a
}

type sender func(subject string) error

func (s sender) Send(_ context.Context, subject, _ string) error { return s(subject) }

func TestSaveMail(t *testing.T) {
	m := newMachine(t)
	m.withFolders()
	store, p, before := kept{"other": "x"}, &post{}, m.text()
	a := m.mailApp(store, p)
	save := func(c config.MailChange, code string, parts ...string) {
		t.Helper()
		had, secret := m.text(), maps.Clone(store)
		err := a.SaveFolders(t.Context(), config.Change{Mail: &c}, m.folders(a).Version)
		if code == "" {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		wantError(t, err, code, parts...)
		if m.text() != had || !maps.Equal(store, secret) {
			t.Errorf("something was saved: %v\n%s", store, m.text())
		}
	}
	if got := m.folders(a).Mail; got != (MailSettings{}) {
		t.Errorf("before: %+v", got)
	}

	mail := config.MailChange{Enabled: true, To: " me@example.com ", Host: "mail.example.com", User: "me"}
	save(mail, "bad-mail", "password is missing")
	mail.Password = "secret 1"
	save(mail, "")
	want := MailSettings{To: "me@example.com", Host: "mail.example.com", User: "me"}
	if got := m.folders(a).Mail; got != want || store[secrets.SMTPPassword] != "secret 1" || strings.Contains(m.text(), "secret") {
		t.Errorf("%+v, %v\n%s", got, store, m.text())
	}

	// The password stays without a new one, but only for the same server and user.
	mail.Password, mail.Port, mail.From = "", 465, "backup@example.com"
	save(mail, "")
	other := mail
	other.Host = "mail.example.org"
	save(other, "bad-mail", "password is missing")
	other = mail
	other.User = "you"
	save(other, "bad-mail", "password is missing")
	mail.Password = "secret 2"
	save(mail, "") // which changes nothing in the file
	if want = (MailSettings{"me@example.com", "backup@example.com", "mail.example.com", 465, "me"}); m.folders(a).Mail != want || store[secrets.SMTPPassword] != "secret 2" {
		t.Errorf("%+v, %v", m.folders(a).Mail, store)
	}

	// Another fault in the same change keeps the old password.
	mail.Password = "secret 3"
	err := a.SaveFolders(t.Context(), config.Change{Mail: &mail, Exclude: config.Rules{Add: []string{m.folder}}}, m.folders(a).Version)
	if err == nil || store[secrets.SMTPPassword] != "secret 2" {
		t.Errorf("%v, %v", err, store)
	}

	save(config.MailChange{}, "")
	if got := m.folders(a).Mail; got != (MailSettings{}) || len(store) != 1 || !strings.HasPrefix(m.text(), before) {
		t.Errorf("off: %+v, %v\n%s", got, store, m.text())
	}
	if len(p.sent) > 0 {
		t.Errorf("sent %q", p.sent)
	}
}

func TestMailThatCannotBeUsed(t *testing.T) {
	m := newMachine(t)
	m.withFolders()
	p := &post{}
	a := m.mailApp(kept{secrets.SMTPPassword: "secret"}, p)
	good := config.MailChange{Enabled: true, To: "me@example.com", Host: "mail.example.com"}
	for want, change := range map[string]func(*config.MailChange){
		"address is missing":     func(c *config.MailChange) { c.To = " " },
		"“me” is not a mail":     func(c *config.MailChange) { c.To = "me" },
		"“x” is not a mail":      func(c *config.MailChange) { c.From = "x" },
		"mail server is missing": func(c *config.MailChange) { c.Host = "" },
		"name of a mail server":  func(c *config.MailChange) { c.Host = "https://mail.example.com" },
		"not a port":             func(c *config.MailChange) { c.Port = 70000 },
		"user name is missing":   func(c *config.MailChange) { c.Password = "x" },
		"user name cannot":       func(c *config.MailChange) { c.User = "a\nb" },
		// The stored one is for no server that is known.
		"password is missing": func(c *config.MailChange) { c.User = "me" },
	} {
		c := good
		change(&c)
		wantError(t, a.TestMail(t.Context(), c), "bad-mail", want)
		wantError(t, a.SaveFolders(t.Context(), config.Change{Mail: &c}, m.folders(a).Version), "bad-mail", want)
	}
	if len(p.sent) > 0 {
		t.Errorf("sent %q", p.sent)
	}
}

func TestTestMailInTheApp(t *testing.T) {
	m := newMachine(t)
	m.withFolders()
	store, p := kept{}, &post{}
	a, before := m.mailApp(store, p), m.text()
	c := config.MailChange{To: "me@example.com", Host: "mail.example.com", User: "me", Password: "typed"}
	if err := a.TestMail(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if want := "test mail: me@example.com  mail.example.com:0 me/typed"; len(p.sent) != 1 || p.sent[0] != want {
		t.Errorf("sent %q, want %q", p.sent, want)
	}
	if m.text() != before || len(store) > 0 {
		t.Errorf("something was saved: %v\n%s", store, m.text())
	}

	// With what is saved, the password need not be typed.
	c.Enabled, c.Password = true, "stored"
	if err := a.SaveFolders(t.Context(), config.Change{Mail: &c}, m.folders(a).Version); err != nil {
		t.Fatal(err)
	}
	c.Password = ""
	if err := a.TestMail(t.Context(), c); err != nil || !strings.HasSuffix(p.sent[len(p.sent)-1], "me/stored") {
		t.Errorf("%v, sent %q", err, p.sent)
	}
	delete(store, secrets.SMTPPassword)
	wantError(t, a.TestMail(t.Context(), c), "bad-mail", "password is missing")

	c.Password = "wrong"
	p.err = fmt.Errorf("%w: 535", alert.ErrLogin)
	err := a.TestMail(t.Context(), c)
	wantError(t, err, "mail-failed", "rejects the login: 535")
	if !strings.Contains(err.(*AppError).Do, "app password") {
		t.Errorf("do: %+v", err)
	}
	p.err = errors.New("no")
	wantError(t, a.TestMail(t.Context(), c), "mail-failed", "was not sent: no")
}
