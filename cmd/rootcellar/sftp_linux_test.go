// SPDX-License-Identifier: MPL-2.0

package main

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/sshconf"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

func TestEndToEndSFTP(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	server := sshtest.Start(t)
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	w.configure(fmt.Sprintf("target: sftp://%s@127.0.0.1:%d/the backup\nfolders: [{path: '%s'}]\n", me.Username, server.Port, w.docs))
	file := filepath.Join(w.docs, "a")
	w.write(file, "a")
	fingerprint := ssh.FingerprintSHA256(server.HostKeys["ed25519"])

	w.answers = []string{"", "y"}
	w.want(1, words("setup"), "ssh-ed25519 ", fingerprint)

	// The key is not on the server yet, so the person is asked to try again.
	publicKey := regexp.MustCompile(`ssh-ed25519 \S+`)
	w.onAnswer = func(question string) {
		if strings.Contains(question, "rejects") {
			w.write(server.AuthorizedKeys, publicKey.FindString(question)+"\n")
		}
	}
	w.want(0, words("setup"), fingerprint, "rejects the login", "Setup is done")

	w.want(0, words("backup"), "1 new")
	shared := filepath.Join(w.data.SSH(), "ssh_config")
	w.write(shared, "what the running copy uses")
	w.want(0, []string{"restore", "latest", file, "--to", filepath.Join(w.dir, "restored")})
	w.wantFile(filepath.Join(w.dir, "restored", "a"), "a")
	if _, err := os.Stat(filepath.Join(server.Login, "the backup", "config")); err != nil {
		t.Error(err)
	}
	if logs, _ := filepath.Glob(filepath.Join(w.data.SSH(), "ssh*-*")); len(logs) != 0 {
		t.Errorf("logs are left: %q", logs)
	}

	w.wantFile(shared, "what the running copy uses")
	w.want(0, words("trust-server"), "not changed")
	other, err := ssh.NewSignerFromKey(sshtest.NewKey(t, "ed25519"))
	if err != nil {
		t.Fatal(err)
	}
	if err := (sshconf.Files{Dir: w.data.SSH()}).Pin("127.0.0.1", server.Port, other.PublicKey()); err != nil {
		t.Fatal(err)
	}
	w.want(1, words("backup"), "trust-server")
	w.want(0, words("status"), "changed its identity")
	w.answers = []string{"no"}
	w.want(1, words("trust-server"), fingerprint, ssh.FingerprintSHA256(other.PublicKey()))
	w.want(1, words("backup"))
	w.want(0, words("trust-server"))
	w.want(0, words("backup"))

	server.Stop()
	output := w.want(1, []string{"restore", "latest", file, "--to", filepath.Join(w.dir, "restored")}, "online")
	if strings.Contains(output, "cut short") {
		t.Errorf("without a connection:\n%s", output)
	}
}
