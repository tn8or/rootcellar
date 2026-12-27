// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"errors"
	"fmt"
	"testing"
)

func exitError(code int, message string) string {
	return fmt.Sprintf(`{"message_type":"exit_error","code":%d,"message":%q}`+"\n", code, message)
}

func TestClassify(t *testing.T) {
	noSession := exitError(1, "Fatal: unable to open repository: unable to start the sftp session")
	ssh := func(line string) string { return "subprocess ssh: " + line + "\n" + noSession }
	tests := []struct {
		name   string
		code   int
		stderr string
		want   Kind
	}{
		{"unreadable files", 3, exitError(3, "Warning: at least one source file could not be read"), Unknown},
		{"no repository", 10, exitError(10, "Fatal: repository does not exist"), NoRepository},
		{"locked", 11, exitError(11, "Fatal: unable to create lock"), Locked},
		{"wrong password", 12, exitError(12, "Fatal: wrong password or no key found"), WrongPassword},
		{"interrupted", 130, "", Interrupted},
		{"key rejected", 1, ssh("u@h: Permission denied (publickey)."), AuthRejected},
		{"host key changed", 1, ssh("Host key verification failed."), HostKeyChanged},
		{"refused", 1, ssh("ssh: connect to host h port 23: Connection refused"), Offline},
		{"no such host", 1, ssh("ssh: Could not resolve hostname h: Name or service not known"), Offline},
		{"timed out", 1, ssh("ssh: connect to host h port 23: Connection timed out"), Offline},
		{"no route", 1, ssh("ssh: connect to host h port 23: No route to host"), Offline},
		{"no network", 1, ssh("ssh: connect to host h port 23: Network is unreachable"), Offline},
		{"reset", 1, ssh("Connection reset by 192.0.2.1 port 23"), Offline},
		{"dropped", 1, "connection lost\n" + exitError(1, "Fatal: unable to save snapshot"), Offline},
		{"target full", 1, exitError(1, "Fatal: unable to save snapshot: write: no space left on device"), TargetFull},
		{"quota", 1, exitError(1, "Fatal: unable to save snapshot: Disk quota exceeded"), TargetFull},
		{"sources missing", 1, "/x does not exist, skipping\n" + exitError(1, "Fatal: all source directories/files do not exist"), SourceMissing},
		{"missing source named like a network error", 1, "/x/timed out does not exist, skipping\n" + exitError(1, "Fatal: all source directories/files do not exist"), SourceMissing},
		{"check errors", 1, exitError(1, "Fatal: repository contains errors"), Damaged},
		{"ciphertext", 1, exitError(1, "Fatal: ciphertext verification failed"), Damaged},
		{"something else", 1, exitError(1, "Fatal: something else"), Unknown},
		{"file name in a JSON line", 1, `{"message_type":"error","error":{"message":"open connection lost.txt: permission denied"},"item":"/x/connection lost.txt"}` + "\n" + exitError(1, "Fatal: something else"), Unknown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Classify(tc.code, "", tc.stderr)
			if err == nil {
				t.Fatal("got nil")
			}
			if err.Kind != tc.want || err.ExitCode != tc.code {
				t.Errorf("got kind %d, code %d, want kind %d, code %d", err.Kind, err.ExitCode, tc.want, tc.code)
			}
			if err.Message == "" || err.Error() == "" {
				t.Error("empty message")
			}
		})
	}
}

func TestClassifySuccess(t *testing.T) {
	if err := Classify(0, "", "connection lost"); err != nil {
		t.Errorf("got %v, want nil", err)
	}
}

func TestClassifyStdout(t *testing.T) {
	stdout := `{"message_type":"error","error":{"message":"connection lost"},"item":"/x/connection lost.txt"}
{"message_type":"status","current_files":["/x/no space left on device"]}
connection refused
`
	if got := Classify(1, stdout, ""); got.Kind != Unknown {
		t.Errorf("other stdout lines: got kind %d, want Unknown", got.Kind)
	}
	got := Classify(1, stdout+exitError(1, "Fatal: repository contains errors"), "")
	if got.Kind != Damaged || got.Message != "Fatal: repository contains errors" {
		t.Errorf("final message on stdout: got kind %d, message %q", got.Kind, got.Message)
	}
}

func TestClassifyFilePermissionIsNotAuth(t *testing.T) {
	if got := Classify(1, "", "open /x: permission denied\n"); got.Kind == AuthRejected {
		t.Error("a file permission error is not AuthRejected")
	}
}

func TestKindOf(t *testing.T) {
	err := fmt.Errorf("backup: %w", &Error{Kind: Locked})
	if KindOf(err) != Locked {
		t.Error("wrapped *Error: want Locked")
	}
	if KindOf(errors.New("x")) != Unknown || KindOf(nil) != Unknown {
		t.Error("other errors: want Unknown")
	}
}
