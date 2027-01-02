// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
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
	SourceExcluded // the exclude rules leave out everything in the folder
	Damaged
	Interrupted
	NotInSnapshot // the file or folder to restore
	LocalDiskFull // on this machine, not on the target
	NoFullAccess  // macOS keeps this program out of some folders; restic never says so
	CannotStart   // something that a backup needs is not there, before restic starts
	TargetRefused // a local target that the system does not let us open

	// About the Photos library of a Mac; restic never says so.
	PhotosRefused    // we may not read it
	PhotosIncomplete // the backup is good, but not all photos are in it yet

	// About a bucket.
	KeyRejected  // the storage does not accept the access key, or does not let it do this
	NoBucket     // the storage answers, but the bucket is not there
	KeptByTarget // a rule of the storage protects the backups, so nothing is deleted
	LocksKept    // such a rule also protects restic's locks, which must come and go

	// WaitsForAccess is NoFullAccess before the first backup, which waits for it.
	WaitsForAccess

	lastKind = WaitsForAccess
)

// Kinds returns every Kind.
func Kinds() []Kind {
	var all []Kind
	for k := Unknown; k <= lastKind; k++ {
		all = append(all, k)
	}
	return all
}

// kindNames are stored in the state, so they must never change.
var kindNames = map[Kind]string{
	Unknown: "unknown", Offline: "offline", AuthRejected: "auth-rejected", HostKeyChanged: "host-key-changed",
	TargetFull: "target-full", WrongPassword: "wrong-password", NoRepository: "no-repository", Locked: "locked",
	SourceMissing: "source-missing", SourceUnreadable: "source-unreadable", SourceExcluded: "source-excluded",
	Damaged: "damaged", Interrupted: "interrupted", NotInSnapshot: "not-in-snapshot", LocalDiskFull: "local-disk-full",
	NoFullAccess: "no-full-access", CannotStart: "cannot-start", TargetRefused: "target-refused",
	PhotosRefused: "photos-refused", PhotosIncomplete: "photos-incomplete",
	KeyRejected: "key-rejected", NoBucket: "no-bucket", KeptByTarget: "kept-by-target", LocksKept: "locks-kept",
	WaitsForAccess: "waits-for-access",
}

func (k Kind) String() string {
	if name, ok := kindNames[k]; ok {
		return name
	}
	return kindNames[Unknown]
}

const sshLimit = 1 << 10

// sshPrefix is how restic marks a line that ssh wrote to stderr.
const sshPrefix = "subprocess ssh: "

// Error is a failed restic run.
type Error struct {
	Kind     Kind
	ExitCode int // -1 if restic did not start, was killed or did not report the failure
	Message  string
	// WrongData is set on Damaged if data was read from the target and was wrong. Other
	// damage may also be a target that has disappeared.
	WrongData bool
	// Items are what a restore reported errors about: paths below its target, with
	// slashes. All that is in a folder may be missing too. So may other files if the restore
	// did not get to its end, which Ended tells. It does not verify the files after an error.
	Items []string
	Ended bool
}

func (e *Error) Error() string {
	if e.Kind == PhotosRefused || e.Kind == PhotosIncomplete { // restic has no part in it
		return e.Message
	}
	if e.ExitCode < 0 {
		return "restic: " + e.Message
	}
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

// wrongText is what restic says when it has read data that is wrong.
const wrongText = "ciphertext verification failed"

// textKinds is searched in order; the first match wins.
var textKinds = []struct {
	kind  Kind
	texts []string
}{
	{HostKeyChanged, []string{"host key verification failed", "no matching host key type found"}},
	{AuthRejected, []string{"permission denied ("}},
	{TargetFull, []string{"no space left on device", "quota exceeded", "not enough space on the disk"}},
	{Offline, []string{"could not connect to", "connection refused", "could not resolve hostname", "timed out", "no route to host",
		"network is unreachable", "connection lost", "connection reset"}},
	{SourceMissing, []string{"all source directories/files do not exist"}},
	{Damaged, []string{"repository contains errors", wrongText, "invalid data returned",
		"file is too short", "unknown blob ", "not found in repository"}},
}

// lostSSH matches what restic and ssh say when the connection has ended, whatever the
// cause. It is only looked for when nothing tells a cause.
var lostSSH = regexp.MustCompile(`(?im)((^|: )ssh command exited: exit status 255|closed by remote host\.?)$`)

const gone = `(no such file or directory|file does not exist|the system cannot find the (file|path) specified\.?)`

// lostData matches messages about a missing data file of the repository, both
// with the reason last and, with a stack trace, with the reason first. The last line is for a
// storage with buckets.
var lostData = regexp.MustCompile(`(?i)^((path .*: )?ReadFull\(<data/[0-9a-f]+>\): open .*` + gone + `(\n|$)` +
	`|(open .*: )?` + gone + `\n(ReadFull\(<data/|Open .*/data/[0-9a-f]{2}/[0-9a-f]{64}\n)` +
	`|(path .*: )?(ReadFull\(<data/[0-9a-f]+>\)|Load\(<data/[0-9a-f]+>, [0-9]+, [0-9]+\) failed): The specified key does not exist\.?)`)

// Classify turns the result of a restic run into an *Error, or nil if exitCode is
// 0. It does not know which paths are local, so it never returns LocalDiskFull.
func Classify(exitCode int, stdout, stderr string) *Error {
	return classify(exitCode, stdout, stderr, func(string) bool { return false })
}

// classify is Classify, where localFull tells whether a text says that a disk on
// this machine is full.
func classify(exitCode int, stdout, stderr string, localFull func(string) bool) *Error {
	if exitCode == 0 {
		return nil
	}
	var final string
	for line := range strings.Lines(stdout) {
		if msg, ok := exitMessage([]byte(line)); ok {
			final = msg
		}
	}
	// JSON lines, per-file errors and notes about missing sources quote file
	// names, which may look like any error. They are never matched. Fatal lines
	// are restic's final message when it does not write it as JSON.
	var plain, fatal, other []string
	var ends string // the lines that may tell that ssh has ended
	for line := range strings.Lines(stderr) {
		line = strings.TrimRight(line, "\r\n")
		if msg, ok := exitMessage([]byte(line)); ok {
			final = msg
			continue
		}
		if line == "" || strings.HasPrefix(line, "{") {
			continue
		}
		plain = append(plain, line)
		switch {
		case strings.HasPrefix(line, "Fatal: "):
			fatal = append(fatal, reason(line))
			ends += quoted.ReplaceAllString(line, "") + "\n"
		case !strings.HasPrefix(line, "error: ") && !strings.HasSuffix(line, " does not exist, skipping"):
			other = append(other, line)
		}
	}

	e := &Error{Kind: Unknown, ExitCode: exitCode, Message: final}
	if final == "" {
		e.Message = strings.Join(plain, "\n")
	} else if ssh := sshLines(plain); ssh != "" {
		e.Message += "\n" + ssh
	}
	if e.Message == "" {
		e.Message = "failed without an error message"
	}
	if kind, ok := exitCodeKinds[exitCode]; ok {
		e.Kind = kind
		return e
	}
	// The final message goes first: earlier lines may be about retries.
	late := strings.Join(fatal, "\n")
	for _, text := range []struct{ reasons, whole string }{
		{reason(final) + "\n" + late, final + "\n" + strings.Join(plain, "\n")},
		{strings.Join(other, "\n"), strings.Join(other, "\n")},
	} {
		if kind := textKind(text.reasons); kind != Unknown {
			e.Kind = kind
			e.WrongData = kind == Damaged && strings.Contains(strings.ToLower(text.reasons), wrongText)
			if kind == TargetFull && localFull(text.whole) {
				e.Kind = LocalDiskFull
			}
			break
		}
	}
	first, _, _ := strings.Cut(final, "\n")
	ends += quoted.ReplaceAllString(first, "") + "\n" + strings.Join(other, "\n")
	if e.Kind == Unknown && lostSSH.MatchString(ends) {
		e.Kind = Offline
	}
	return e
}

// quoted matches quoted text. The first group is set if it is the server's
// reason, as in `sftp: "Disk quota exceeded" (SSH_FX_FAILURE)`.
var quoted = regexp.MustCompile(`(sftp: )?"(\\.|[^"\\])*"`)

// reason is the end of a message, which says what went wrong. What comes before
// it, and anything quoted except the server's reason, may be a path or pattern.
func reason(message string) string {
	message, _, _ = strings.Cut(strings.TrimSpace(message), "invalid pattern(s) provided:\n")
	message = quoted.ReplaceAllStringFunc(message, func(s string) string {
		if strings.HasPrefix(s, "sftp: ") {
			return s
		}
		return ""
	})
	if i := strings.LastIndex(message, ": "); i >= 0 {
		message = message[i+2:]
	}
	message, _, _ = strings.Cut(message, "\n")
	return message
}

func textKind(text string) Kind {
	text = strings.ToLower(text)
	for _, k := range textKinds {
		for _, t := range k.texts {
			if strings.Contains(text, t) {
				return k.kind
			}
		}
	}
	return Unknown
}

// sshLines returns the last whole lines from ssh that fit in sshLimit bytes.
func sshLines(plain []string) string {
	var kept []string
	size := 0
	for _, line := range slices.Backward(plain) {
		if !strings.HasPrefix(line, sshPrefix) {
			continue
		}
		// A line is never cut, as that could leave part of a password.
		if size += len(line) + 1; size > sshLimit {
			break
		}
		kept = append(kept, line)
	}
	slices.Reverse(kept)
	return strings.Join(kept, "\n")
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
