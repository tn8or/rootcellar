// SPDX-License-Identifier: MPL-2.0

package secrets

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	// service is what Keychain Access shows as the name of our items.
	service = "Rootcellar"

	// maxLine is the longest line that security -i reads together with its line
	// break. It would run the rest of a longer one as another command.
	maxLine = 4094

	exitNotFound = 44 // errSecItemNotFound, -25300, as an exit code
)

// Variables for the tests.
var (
	securityTool    = "/usr/bin/security"
	securityTimeout = 30 * time.Second
)

// keychain keeps secrets in the macOS Keychain through the security tool. As
// the tool that makes an item may also read it, there is no prompt.
//
// The values are stored as base64, because the tool prints a value with other
// than printable ASCII characters as hex, with nothing to tell the two apart.
type keychain struct {
	path string // the keychain file; empty means the user's default keychain
}

// Default returns this system's store, the Keychain. It keeps nothing in dir.
func Default(dir string) Store { return keychain{} }

func (k keychain) Get(name string) (string, error) {
	out, err := k.run("find-generic-password", "-s", service, "-a", name, "-w")
	if err != nil {
		return "", err
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(out)))
	if err != nil {
		// The error of the decoder is left out, as it is about the secret.
		return "", fmt.Errorf("the keychain item %s of %s was not written by us", name, service)
	}
	return string(b), nil
}

func (k keychain) Set(name, value string) error {
	// -U replaces an earlier value. Without -T it keeps the item's access list,
	// as changing that would show a prompt.
	command := []string{"add-generic-password", "-U", "-s", service, "-a", name, "-w", encode(value)}
	if k.path != "" {
		command = append(command, k.path)
	}
	for i, arg := range command {
		command[i] = quote(arg)
	}
	line := strings.Join(command, " ")
	if len(line) > maxLine {
		return fmt.Errorf("the secret %s is too long for the keychain", name)
	}

	// On stdin, as every user can see the arguments of a process.
	// The output is not used, as it could quote the command.
	if _, _, err := security(line+"\n", "-i"); err != nil {
		return fmt.Errorf("store %s in the keychain: security add-generic-password: %w", name, err)
	}
	// In this mode the tool does not report every failure in its exit code.
	if got, err := k.Get(name); err != nil {
		return fmt.Errorf("read %s back from the keychain: %w", name, err)
	} else if got != value {
		return fmt.Errorf("the keychain did not store %s correctly", name)
	}
	return nil
}

func (k keychain) Delete(name string) error {
	_, err := k.run("delete-generic-password", "-s", service, "-a", name)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// run runs a command that neither takes a secret nor prints one on stderr.
func (k keychain) run(args ...string) ([]byte, error) {
	if k.path != "" {
		args = append(args, k.path)
	}
	out, stderr, err := security("", args...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == exitNotFound {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("security %s: %w: %s", args[0], err, bytes.TrimSpace(stderr))
	}
	return out, nil
}

// security runs the tool, and stops it if it waits for an answer to a prompt.
func security(stdin string, args ...string) (stdout, stderr []byte, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), securityTimeout)
	defer cancel()
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, securityTool, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &out, &errOut
	err = cmd.Run()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("no answer after %v; the keychain may be locked", securityTimeout)
	}
	return out.Bytes(), errOut.Bytes(), err
}

func encode(value string) string {
	return base64.StdEncoding.EncodeToString([]byte(value))
}

// quote makes s one argument on a line for security -i, which takes the
// character after a backslash literally, also between quotes. A line break
// cannot be written, but none of our arguments has one.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
