// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"net"
	"net/mail"
	"strings"
	"unicode"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/secrets"
)

// MailSettings is who gets mail about problems, and how it is sent. The password is not here,
// and not read to show the page.
type MailSettings struct {
	To   string `json:"to"` // "" if no mail is sent
	From string `json:"from"`
	Host string `json:"host"`
	Port int    `json:"port"` // 0 for the usual one
	User string `json:"user"`
}

func mailOf(a config.Alert) MailSettings {
	return MailSettings{To: a.MailTo, From: a.MailFrom, Host: a.SMTPHost, Port: a.SMTPPort, User: a.SMTPUser}
}

// checkedMail is a change of the mail settings that can be used.
type checkedMail struct {
	change config.MailChange
	store  secrets.Store
}

func badMail(text, do string) error { return &AppError{"bad-mail", text, do} }

// checkMail looks at what the person has typed. The stored password is only used for the
// server and the user that it was stored for, so that no other server ever gets it.
func (c *call) checkMail(m config.MailChange, now config.Alert) (checkedMail, error) {
	checked := checkedMail{store: c.Secrets(c.dir.Secrets(), c.dataDir != "")}
	if !m.Enabled {
		return checked, nil
	}
	for _, text := range []*string{&m.To, &m.From, &m.Host, &m.User} {
		*text = strings.TrimSpace(*text)
	}
	checked.change = m
	isAddress := func(text string) bool {
		_, err := mail.ParseAddress(text)
		return err == nil && !strings.ContainsFunc(text, unicode.IsControl)
	}
	switch {
	case m.To == "":
		return checked, badMail("Your mail address is missing.", "Type where the mail should go.")
	case !isAddress(m.To):
		return checked, badMail("“"+m.To+"” is not a mail address.", "Check what you have typed.")
	case m.From != "" && !isAddress(m.From):
		return checked, badMail("“"+m.From+"” is not a mail address.", "Check what you have typed, or leave the sender empty.")
	case m.Host == "":
		return checked, badMail("The mail server is missing.", "Your mail provider can tell you its name.")
	case !isHost(m.Host):
		return checked, badMail("This is not the name of a mail server.", "Type only the name, as in smtp.gmail.com. The port has its own field.")
	case m.Port < 0 || m.Port > 65535:
		return checked, badMail("This is not a port.", "Type a number from 1 to 65535, or leave the field empty.")
	case strings.ContainsFunc(m.User, unicode.IsControl):
		return checked, badMail("The user name cannot be used.", "Check what you have typed.")
	case m.User == "" && m.Password != "":
		return checked, badMail("The user name is missing.", "It is often your mail address.")
	case m.User == "" || m.Password != "":
		return checked, nil
	case m.Host != now.SMTPHost || m.User != now.SMTPUser:
		return checked, badMail("The password is missing.", "Type the password for "+m.User+" at "+m.Host+".")
	}
	if _, err := checked.password(); errors.Is(err, secrets.ErrNotFound) {
		return checked, badMail("The password is missing.", "None is stored on this computer. Type it again.")
	} else if err != nil {
		return checked, badMail("The stored password cannot be read: "+err.Error(), "Type it again.")
	}
	return checked, nil
}

func (m checkedMail) password() (string, error) {
	if m.change.Password != "" {
		return m.change.Password, nil
	}
	password, err := m.store.Get(secrets.SMTPPassword)
	if err == nil && password == "" {
		err = secrets.ErrNotFound
	}
	return password, err
}

// save stores the password and then calls write, which saves the rest. If that fails, the
// password is as before, as it would be for another server.
func (m checkedMail) save(write func() error) error {
	if m.change.Password == "" {
		if err := write(); err != nil {
			return err
		}
		if m.change.User == "" { // no mail, or no login
			m.store.Delete(secrets.SMTPPassword) // if it stays, nothing uses it
		}
		return nil
	}
	old, oldErr := m.store.Get(secrets.SMTPPassword)
	if err := m.store.Set(secrets.SMTPPassword, m.change.Password); err != nil {
		return &AppError{"other", "The password for the mail server could not be saved: " + err.Error() + ". " + nothingSaved, "Check that you are logged in as the person who made the setup."}
	}
	err := write()
	if err != nil && oldErr == nil {
		m.store.Set(secrets.SMTPPassword, old)
	} else if err != nil {
		m.store.Delete(secrets.SMTPPassword)
	}
	return err
}

// TestMail sends a mail with settings that need not be saved. It saves nothing.
func (a *App) TestMail(ctx context.Context, change config.MailChange) (err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return Explain(err)
	}
	_, _, cfg, err := c.settings()
	if err != nil {
		return err
	}
	change.Enabled = true
	m, err := c.checkMail(change, cfg.Alert)
	if err != nil {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, mailTimeout)
	defer cancel()
	with := config.Alert{MailTo: m.change.To, MailFrom: m.change.From, SMTPHost: m.change.Host, SMTPPort: m.change.Port, SMTPUser: m.change.User}
	if err := sendTest(limited, c.Mail(with, m.password)); err != nil {
		return &AppError{"mail-failed", "The mail was not sent: " + err.Error(), mailAdvice(err)}
	}
	// What runs may have failed to send with the same settings before.
	with.NoSuccessFor = cfg.Alert.NoSuccessFor
	if holder, held := c.dir.Holder(); held && holder.Command == "run" && holder.Config == cfg.Fingerprint() && with == cfg.Alert && m.change.Password == "" {
		c.dir.RequestMailWorks() // or the window tells about it until the next mail
	}
	return nil
}

func mailAdvice(err error) string {
	var network net.Error
	switch {
	case errors.Is(err, alert.ErrLogin):
		return "Check the user name and the password. Some providers, such as Gmail and iCloud, need an app password, which you make on their website."
	case errors.As(err, &network):
		return "Check the name of the mail server and the port, and that this computer is online."
	}
	return "Check the settings with your mail provider."
}
