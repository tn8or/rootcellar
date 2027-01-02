// SPDX-License-Identifier: MPL-2.0

// Package transfer makes and reads the encrypted file that carries a prepared setup
// to another computer.
package transfer

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"filippo.io/age"
	"filippo.io/age/armor"

	"github.com/tn8or/rootcellar/internal/code"
)

// Bundle is the content of the file.
type Bundle struct {
	Version      int    `json:"version"`  // set by Seal
	System       string `json:"system"`   // runtime.GOOS of the computer that exported
	Config       string `json:"config"`   // the text of config.yaml
	RepoKey      string `json:"repo_key"` // the daily key
	RepositoryID string `json:"repository_id"`
	RecoveryKey  string `json:"recovery_key"`  // the ID of the key, not the code
	SSHKey       string `json:"ssh_key"`       // private key in PEM; empty for a local target
	HostKey      string `json:"host_key"`      // as in authorized_keys; empty for a local target
	SMTPPassword string `json:"smtp_password"` // empty if there is none
	// BucketKey is as in the secrets; empty if the backups do not go to a bucket.
	BucketKey string `json:"bucket_key,omitempty"`
	// Offered has the suggested exclude rules that the person has decided about, one on each
	// line. It is for the same system only.
	Offered string `json:"offered,omitempty"`
}

// Open returns these errors, or one that says that the file is damaged.
var (
	ErrPassword = errors.New("the password does not open the file, or the file is damaged")
	ErrNotOurs  = errors.New("this is not a file from rootcellar export")
	ErrNewer    = errors.New("the file is from a newer version of Rootcellar, so this one must be updated first")

	errDamaged = errors.New("the file is damaged or not complete, so it must be sent or exported again")
)

// IsDamaged tells if that is what an error of Open says.
func IsDamaged(err error) bool { return errors.Is(err, errDamaged) }

const (
	version = 1

	// MaxSize is the most bytes that a file from Seal has.
	MaxSize = 1 << 20

	// maxWorkFactor keeps a hostile file from taking more than some seconds and
	// 512 MB of memory. It leaves room for a higher default than the 18 of today.
	maxWorkFactor = 19
)

// workFactor is for the tests. 0 means the default of age, which takes about a second.
var workFactor int

// Lower case, so that it does not look like a recovery code.
var passwordFormat = code.Format{Groups: 4, LowerCase: true}

// NewPassword returns 80 random bits as 4 groups of 4 characters.
func NewPassword() string { return passwordFormat.New() }

// NormalizePassword returns a typed or pasted password as NewPassword wrote it.
// What code.Format.Normalize ignores does not matter.
func NormalizePassword(typed string) string { return passwordFormat.Normalize(typed) }

// Seal returns the file with b. password is from NewPassword.
func Seal(b Bundle, password string) ([]byte, error) {
	b.Version = version
	plain, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	recipient, err := age.NewScryptRecipient(NormalizePassword(password))
	if err != nil {
		return nil, err
	}
	if workFactor != 0 {
		recipient.SetWorkFactor(workFactor)
	}
	data, err := encrypt(plain, recipient)
	if err == nil && len(data) > MaxSize {
		return nil, errors.New("the setup is too large to export")
	}
	return data, err
}

func encrypt(plain []byte, to age.Recipient) ([]byte, error) {
	var out bytes.Buffer
	armored := armor.NewWriter(&out)
	w, err := age.Encrypt(armored, to)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plain); err != nil {
		return nil, err
	}
	if err := errors.Join(w.Close(), armored.Close()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Open returns the content of a file from Seal. Its errors hold nothing from the file.
func Open(data []byte, password string) (Bundle, error) {
	data = bytes.TrimPrefix(data, []byte("\ufeff")) // from a program that saved it as text
	if len(data) > MaxSize || !bytes.HasPrefix(bytes.TrimSpace(data), []byte(armor.Header)) {
		return Bundle{}, ErrNotOurs
	}
	password = NormalizePassword(password)
	if password == "" {
		return Bundle{}, ErrPassword
	}
	identity, err := age.NewScryptIdentity(password)
	if err != nil {
		return Bundle{}, err
	}
	identity.SetMaxWorkFactor(maxWorkFactor)

	r, err := age.Decrypt(armor.NewReader(bytes.NewReader(data)), identity)
	var noMatch *age.NoIdentityMatchError
	if errors.As(err, &noMatch) {
		if !slices.Contains(noMatch.StanzaTypes, "scrypt") {
			return Bundle{}, ErrNotOurs // it is not for a password
		}
		return Bundle{}, ErrPassword
	} else if err != nil {
		return Bundle{}, errDamaged
	}
	plain, err := io.ReadAll(r)
	if err != nil {
		return Bundle{}, errDamaged
	}
	return decode(plain)
}

func decode(plain []byte) (Bundle, error) {
	// The version comes first, as a newer one may have other fields.
	var head struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(plain, &head); err != nil || head.Version < 1 {
		return Bundle{}, ErrNotOurs
	}
	if head.Version > version {
		return Bundle{}, ErrNewer
	}
	var b Bundle
	if err := json.Unmarshal(plain, &b); err != nil {
		return Bundle{}, ErrNotOurs
	}
	return b, nil
}
