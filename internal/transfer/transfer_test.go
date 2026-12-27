// SPDX-License-Identifier: MPL-2.0

package transfer

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"filippo.io/age"
	"filippo.io/age/armor"
)

func TestMain(m *testing.M) {
	workFactor = 4 // the default takes a second
	os.Exit(m.Run())
}

func testBundle() Bundle {
	return Bundle{
		Version:      1,
		System:       "darwin",
		Config:       "target: sftp://u12345@example.com/backup # <own> & æøå\nfolders: [{path: ~/Documents}]\n",
		RepoKey:      "daily-key-of-the-repository",
		RepositoryID: "id-of-the-repository",
		RecoveryKey:  "id-of-the-recovery-key",
		SSHKey:       "-----BEGIN OPENSSH PRIVATE KEY-----\nprivate-key-of-ssh\n-----END OPENSSH PRIVATE KEY-----\n",
		HostKey:      "ssh-ed25519 host-key-of-the-server",
		SMTPPassword: `mail "password" \ æøå`,
	}
}

func seal(t *testing.T, b Bundle, password string) []byte {
	t.Helper()
	data, err := Seal(b, password)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// sealText makes a file like ours with other content.
func sealText(t *testing.T, content string, to age.Recipient) []byte {
	t.Helper()
	data, err := encrypt([]byte(content), to)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func passwordRecipient(t *testing.T, password string) age.Recipient {
	t.Helper()
	r, err := age.NewScryptRecipient(password)
	if err != nil {
		t.Fatal(err)
	}
	r.SetWorkFactor(workFactor)
	return r
}

// costly claims more work than Open accepts, without doing it.
type costly struct{ age.Recipient }

func (c costly) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	stanzas, err := c.Recipient.Wrap(fileKey)
	if err == nil {
		stanzas[0].Args[1] = "20"
	}
	return stanzas, err
}

func TestSealOpen(t *testing.T) {
	b, password := testBundle(), NewPassword()
	first, second := seal(t, b, password), seal(t, b, password)
	for _, data := range [][]byte{first, second, bytes.ReplaceAll(first, []byte("\n"), []byte("\r\n")),
		append([]byte("\ufeff"), first...)} {
		if got, err := Open(data, password); err != nil || got != b {
			t.Errorf("Open = %+v, %v, want %+v", got, err, b)
		}
	}
	if bytes.Equal(first, second) {
		t.Error("the same setup gives the same file twice")
	}

	raw, err := io.ReadAll(armor.NewReader(bytes.NewReader(first)))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{b.RepoKey, b.SSHKey, "private-key-of-ssh", b.SMTPPassword, b.HostKey, "u12345", password} {
		for _, form := range []string{secret, base64.StdEncoding.EncodeToString([]byte(secret))} {
			if bytes.Contains(first, []byte(form)) || bytes.Contains(raw, []byte(form)) {
				t.Errorf("the file holds %q", form)
			}
		}
	}
}

// The caller cannot make a file that Open refuses.
func TestSealPrepares(t *testing.T) {
	b, password := testBundle(), NewPassword()
	want := b
	for _, b.Version = range []int{0, 2} {
		if got, err := Open(seal(t, b, " "+strings.ToUpper(password)), password); err != nil || got != want {
			t.Errorf("version %d: %+v, %v", b.Version, got, err)
		}
	}
}

func TestSealTooLarge(t *testing.T) {
	b := testBundle()
	b.Config = strings.Repeat("#", maxSize)
	if _, err := Seal(b, NewPassword()); err == nil {
		t.Error("made a file that Open refuses")
	}
}

func TestOpenRefuses(t *testing.T) {
	password := NewPassword()
	good := seal(t, testBundle(), password)
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}

	for name, tt := range map[string]struct {
		data     []byte
		password string
		want     error
	}{
		"wrong password":     {good, NewPassword(), ErrPassword},
		"no password":        {good, "", ErrPassword},
		"empty file":         {nil, password, ErrNotOurs},
		"white space":        {[]byte(" \n"), password, ErrNotOurs},
		"other text":         {[]byte("target: sftp://u12345@example.com/backup\n"), password, ErrNotOurs},
		"another key":        {sealText(t, "{}", identity.Recipient()), password, ErrNotOurs},
		"other content":      {sealText(t, "a letter", passwordRecipient(t, password)), password, ErrNotOurs},
		"other JSON":         {sealText(t, `{"name": "a letter"}`, passwordRecipient(t, password)), password, ErrNotOurs},
		"too large":          {append(bytes.Clone(good), bytes.Repeat([]byte("\n"), maxSize)...), password, ErrNotOurs},
		"newer":              {sealText(t, `{"version": 2}`, passwordRecipient(t, password)), password, ErrNewer},
		"newer, other types": {sealText(t, `{"version": 3, "config": {"text": ""}}`, passwordRecipient(t, password)), password, ErrNewer},
		"too much work":      {sealText(t, "{}", costly{passwordRecipient(t, password)}), password, errDamaged},
		"text after it":      {append(bytes.Clone(good), "more"...), password, errDamaged},
	} {
		got, err := Open(tt.data, tt.password)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: error %v, want %v", name, err, tt.want)
		}
		if got != (Bundle{}) {
			t.Errorf("%s: returned %+v", name, got)
		}
		wantNoSecret(t, err, password)
	}
}

func TestOpenDamaged(t *testing.T) {
	password := NewPassword()
	good := bytes.TrimSpace(seal(t, testBundle(), password))
	for i := range good {
		if _, err := Open(good[:i], password); err == nil {
			t.Errorf("opened when cut to %d of %d bytes", i, len(good))
		} else {
			wantNoSecret(t, err, password)
		}
		changed := bytes.Clone(good)
		changed[i] ^= 1
		if _, err := Open(changed, password); err == nil {
			t.Errorf("opened with byte %d of %d changed", i, len(good))
		} else {
			wantNoSecret(t, err, password)
		}
	}
	// The end of the file says nothing about the password.
	if !strings.Contains(ErrPassword.Error(), "damaged") {
		t.Errorf("%q does not say that the file may be damaged", ErrPassword)
	}
	if _, err := Open(good[:len(good)-100], password); !errors.Is(err, errDamaged) {
		t.Errorf("cut short: %v, want %v", err, errDamaged)
	}
}

func wantNoSecret(t *testing.T, err error, password string) {
	t.Helper()
	if err == nil {
		return
	}
	for _, secret := range []string{password, "u12345", "letter", "daily-key", "private-key"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the error %q holds %q", err, secret)
		}
	}
}

func TestPasswordForms(t *testing.T) {
	password := NewPassword()
	if !regexp.MustCompile(`^([a-z2-7]{4}-){3}[a-z2-7]{4}$`).MatchString(password) {
		t.Fatalf("password %q", password)
	}
	if NewPassword() == password {
		t.Error("the same password twice")
	}
	data := seal(t, testBundle(), password)
	for name, typed := range map[string]string{
		"as shown":        password,
		"upper case":      strings.ToUpper(password),
		"spaces around":   " \t" + password + "\r\n",
		"spaces":          strings.ReplaceAll(password, "-", " "),
		"no dashes":       strings.ReplaceAll(password, "-", ""),
		"en dashes":       strings.ReplaceAll(password, "-", "–"),
		"em dashes":       strings.ReplaceAll(password, "-", " — "),
		"hard hyphens":    strings.ReplaceAll(password, "-", "\u2011"),
		"minus signs":     strings.ReplaceAll(password, "-", "\u2212"),
		"quoted":          "\u201c" + password + "\u201d.",
		"no-break spaces": strings.ReplaceAll(password, "-", "\u00a0"),
	} {
		if got := NormalizePassword(typed); got != password {
			t.Errorf("%s: %q, want %q", name, got, password)
		}
		if _, err := Open(data, typed); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := NormalizePassword(" Something else "); got != "Something else" {
		t.Errorf("another text became %q", got)
	}
}
