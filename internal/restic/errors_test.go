// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"errors"
	"fmt"
	"strings"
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
		{"host key type changed", 1, ssh("Unable to negotiate with 192.0.2.1 port 23: no matching host key type found. Their offer: ssh-rsa"), HostKeyChanged},
		{"refused", 1, ssh("ssh: connect to host h port 23: Connection refused"), Offline},
		{"no such host", 1, ssh("ssh: Could not resolve hostname h: Name or service not known"), Offline},
		{"timed out", 1, ssh("ssh: connect to host h port 23: Connection timed out"), Offline},
		{"no route", 1, ssh("ssh: connect to host h port 23: No route to host"), Offline},
		{"no network", 1, ssh("ssh: connect to host h port 23: Network is unreachable"), Offline},
		{"reset", 1, ssh("Connection reset by 192.0.2.1 port 23"), Offline},
		{"dropped", 1, "connection lost\n" + exitError(1, "Fatal: unable to save snapshot"), Offline},
		{"ssh ended", 1, exitError(1, "Fatal: unable to save snapshot: error flushing repository: ssh command exited: exit status 255"), Offline},
		{"ssh ended, plain", 1, "ssh command exited: exit status 255\n", Offline},
		{"closed by the server", 1, "subprocess ssh: Connection to 192.0.2.1 closed by remote host.\n" + exitError(1, "Fatal: unable to save snapshot: EOF"), Offline},
		{"closed during the login", 1, ssh("kex_exchange_identification: Connection closed by remote host"), Offline},
		{"ssh ended after a rejected key", 1, "subprocess ssh: u@h: Permission denied (publickey).\nsubprocess ssh: Connection closed by remote host\n" + exitError(1, "Fatal: unable to open repository: ssh command exited: exit status 255"), AuthRejected},
		{"ssh ended after a changed host key", 1, "subprocess ssh: Host key verification failed.\n" + exitError(1, "Fatal: unable to open repository: ssh command exited: exit status 255"), HostKeyChanged},
		{"ssh ended with a full target", 1, "write: no space left on device\n" + exitError(1, "Fatal: unable to save snapshot: ssh command exited: exit status 255"), TargetFull},
		{"ssh did not start", 1, exitError(1, "Fatal: unable to open repository: ssh command exited: exit status 127"), Unknown},
		{"file named like the end of ssh", 1, "error: open /x/closed by remote host\n" + exitError(1, `Fatal: "ssh command exited: exit status 255" is bad`), Unknown},
		{"target full", 1, exitError(1, "Fatal: unable to save snapshot: write: no space left on device"), TargetFull},
		{"quota", 1, exitError(1, "Fatal: unable to save snapshot: Disk quota exceeded"), TargetFull},
		{"sources missing", 1, "/x does not exist, skipping\n" + exitError(1, "Fatal: all source directories/files do not exist"), SourceMissing},
		{"missing source named like a network error", 1, "/x/timed out does not exist, skipping\n" + exitError(1, "Fatal: all source directories/files do not exist"), SourceMissing},
		{"check errors", 1, exitError(1, "Fatal: repository contains errors"), Damaged},
		{"ciphertext", 1, exitError(1, "Fatal: ciphertext verification failed"), Damaged},
		{"something else", 1, exitError(1, "Fatal: something else"), Unknown},
		{"file name in a JSON line", 1, `{"message_type":"error","error":{"message":"open connection lost.txt: permission denied"},"item":"/x/connection lost.txt"}` + "\n" + exitError(1, "Fatal: something else"), Unknown},
		{"restore of a missing path", 1, exitError(1, "path Connection lost: not found"), Unknown},
		{"restore into a file", 1, exitError(1, "cannot create target directory: mkdir /x/connection lost: not a directory"), Unknown},
		{"restore target full", 1, exitError(1, "cannot create target directory: mkdir /x/y: no space left on device"), TargetFull},
		{"no such snapshot", 1, exitError(1, `no matching ID found for prefix "x connection lost"`), Unknown},
		{"dump of a missing path", 1, `Fatal: cannot dump file: path "/connection lost" not found in snapshot` + "\n", Unknown},
		{"missing source with a newline in its name", 1, "/x/connection lost\ny does not exist, skipping\n" + exitError(1, "Fatal: all source directories/files do not exist"), SourceMissing},
		{"retries before check errors", 1, "Load(<data/1>) returned error, retrying: i/o timed out\nconnection lost\n" + exitError(1, "Fatal: repository contains errors"), Damaged},
		{"invalid exclude pattern", 1, exitError(1, "Fatal: --exclude: invalid pattern(s) provided:\n[connection lost"), Unknown},
		{"invalid exclude pattern with a colon", 1, exitError(1, "Fatal: --exclude: invalid pattern(s) provided:\n[a: connection lost"), Unknown},
		{"hint after the reason", 1, exitError(1, "Fatal: something else\ntry again if the connection timed out"), Unknown},
		{"newline in a path", 1, exitError(1, "cannot create target directory: mkdir /x/a\nb: no space left on device"), TargetFull},
		{"quota from the SFTP server", 1, exitError(1, `Fatal: unable to save snapshot: sftp: "Disk quota exceeded" (SSH_FX_FAILURE)`), TargetFull},
		{"quoted path that looks like an SFTP error", 1, exitError(1, `no matching ID found for prefix "x sftp: \"quota exceeded\""`), Unknown},
		{"disk full on Windows", 1, exitError(1, `cannot create target directory: mkdir C:\x: There is not enough space on the disk.`), TargetFull},
		{"damaged key file", 1, exitError(1, "Fatal: LoadRaw(<key/c14e767d35>): invalid data returned"), Damaged},
		{"truncated data file", 1, "Load(<data/f973bc86d2>, 300050, 44) failed: file is too short: unexpected EOF\n" + exitError(1, "Fatal: There were 2 errors"), Damaged},
		{"connection dropped inside a data file", 1, "Load(<data/f973bc86d2>, 300050, 44) failed: file is too short: unexpected EOF\nLoad(<data/f973bc86d2>, 300050, 44) returned error, retrying after 1.3s: connection lost\n" + exitError(1, "Fatal: There were 2 errors"), Offline},
		{"content missing from the index", 1, exitError(1, "Unknown blob 9118ad97fc2e5e5e790845c5b74be5b6f49ea18e70e0f832769dbcef962fbde3\ngithub.com/restic/restic/internal/restorer.(*fileRestorer).forEachBlob"), Damaged},
		{"folder missing from the index", 1, exitError(1, "path tmp: id 9118ad97fc2e5e5e790845c5b74be5b6f49ea18e70e0f832769dbcef962fbde3 not found in repository"), Damaged},
		{"plain per-file error", 1, "error: open /x/connection lost.txt\n" + exitError(1, "Fatal: something else"), Unknown},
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

func TestClassifyWrongData(t *testing.T) {
	for message, want := range map[string]bool{
		"Fatal: ciphertext verification failed":                               true,
		"Fatal: repository contains errors":                                   false,
		"Fatal: LoadRaw(<key/c14e767d35>): invalid data returned":             false,
		`Fatal: "ciphertext verification failed": repository contains errors`: false,
	} {
		if e := Classify(1, "", exitError(1, message)); e.Kind != Damaged || e.WrongData != want {
			t.Errorf("%q: kind %d, wrong data %v, want %v", message, e.Kind, e.WrongData, want)
		}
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

func TestClassifyMessageKeepsSSHLines(t *testing.T) {
	final := "Fatal: unable to start the sftp session"
	stderr := strings.Repeat("subprocess ssh: "+strings.Repeat("-", 100)+"\n", 100) +
		"some other line\nsubprocess ssh: u@h: Permission denied (publickey).\n" + exitError(1, final)
	got := Classify(1, "", stderr).Message
	if !strings.HasPrefix(got, final+"\n") || !strings.HasSuffix(got, "\nsubprocess ssh: u@h: Permission denied (publickey).") {
		t.Errorf("message %q", got)
	}
	if strings.Contains(got, "some other line") || len(got) > len(final)+1100 {
		t.Errorf("message of %d bytes: %q", len(got), got)
	}
}

func TestKindNames(t *testing.T) {
	seen := map[string]bool{}
	for kind := Unknown; kind <= lastKind; kind++ {
		if seen[kind.String()] {
			t.Errorf("kind %d has the name %s of another one", kind, kind)
		}
		seen[kind.String()] = true
	}
	if got := (PhotosIncomplete + 100).String(); got != "unknown" {
		t.Errorf("no kind: %q", got)
	}
}

// -1 is our own mark for "no exit code", and says nothing to a person.
func TestErrorWithoutExitCode(t *testing.T) {
	if got := (&Error{Kind: Offline, ExitCode: -1, Message: "nobody answers"}).Error(); got != "restic: nobody answers" {
		t.Errorf("got %q", got)
	}
	if got := (&Error{Kind: Offline, ExitCode: 1, Message: "nobody answers"}).Error(); got != "restic: nobody answers (exit code 1)" {
		t.Errorf("got %q", got)
	}
}
