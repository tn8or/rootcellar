// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Kind says why restic failed.
type Kind int

const (
	Unknown Kind = iota
	Offline
	AuthRejected
	HostKeyChanged
	TargetFull
	WrongPassword
	NoRepository
	Locked
	SourceMissing
	SourceUnreadable
	Damaged
	Interrupted
)

// Error is a failed restic run.
type Error struct {
	Kind     Kind
	ExitCode int // -1 if restic did not start or was killed
	Message  string
}

func (e *Error) Error() string {
	return fmt.Sprintf("restic: %s (exit code %d)", e.Message, e.ExitCode)
}

// KindOf returns the Kind of the *Error in err, or Unknown if there is none.
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return Unknown
}

var exitCodeKinds = map[int]Kind{
	3:   Unknown, // unreadable files; the text must not decide
	10:  NoRepository,
	11:  Locked,
	12:  WrongPassword,
	130: Interrupted,
}

// textKinds is searched in order; the first match wins.
var textKinds = []struct {
	kind  Kind
	texts []string
}{
	{HostKeyChanged, []string{"host key verification failed"}},
	{AuthRejected, []string{"permission denied ("}},
	{TargetFull, []string{"no space left on device", "quota exceeded"}},
	{Offline, []string{"connection refused", "could not resolve hostname", "timed out", "no route to host",
		"network is unreachable", "connection lost", "connection reset"}},
	{SourceMissing, []string{"all source directories/files do not exist"}},
	{Damaged, []string{"repository contains errors", "ciphertext verification failed"}},
}

// Classify turns the result of a restic run into an *Error, or nil if exitCode is 0.
func Classify(exitCode int, stdout, stderr string) *Error {
	if exitCode == 0 {
		return nil
	}
	var final string
	for line := range strings.Lines(stdout) {
		if msg, ok := exitMessage([]byte(line)); ok {
			final = msg
		}
	}
	// JSON lines and notes about missing sources quote file names, which may
	// look like any error. Only the rest of stderr is matched.
	var plain []string
	for line := range strings.Lines(stderr) {
		line = strings.TrimRight(line, "\r\n")
		if msg, ok := exitMessage([]byte(line)); ok {
			final = msg
		} else if line != "" && !strings.HasPrefix(line, "{") && !strings.HasSuffix(line, " does not exist, skipping") {
			plain = append(plain, line)
		}
	}

	e := &Error{Kind: Unknown, ExitCode: exitCode, Message: final}
	if e.Message == "" {
		e.Message = strings.Join(plain, "\n")
	}
	if e.Message == "" {
		e.Message = "failed without an error message"
	}
	if kind, ok := exitCodeKinds[exitCode]; ok {
		e.Kind = kind
		return e
	}
	text := strings.ToLower(strings.Join(plain, "\n") + "\n" + final)
	for _, k := range textKinds {
		for _, t := range k.texts {
			if strings.Contains(text, t) {
				e.Kind = k.kind
				return e
			}
		}
	}
	return e
}

// exitMessage returns the message of an exit_error line.
func exitMessage(line []byte) (string, bool) {
	if !bytes.Contains(line, []byte(`"exit_error"`)) {
		return "", false
	}
	var m struct {
		Type    string `json:"message_type"`
		Message string `json:"message"`
	}
	if json.Unmarshal(line, &m) != nil || m.Type != "exit_error" {
		return "", false
	}
	return m.Message, true
}
