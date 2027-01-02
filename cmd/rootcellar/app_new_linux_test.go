// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os/user"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

func TestAppNewOnServer(t *testing.T) {
	w := newComputer(t)
	server := sshtest.Start(t)
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	a := w.app()
	place := cli.Place{Kind: "server", Host: "127.0.0.1", User: me.Username, Port: server.Port}
	begun, err := a.SetPlace(t.Context(), place)
	wantNext(t, begun, err, "approve")
	w.onlyDocs(a)

	fingerprint := ssh.FingerprintSHA256(server.HostKeys["ed25519"])
	wantCode(t, a.ApproveServer(t.Context(), fingerprint), "other") // as nobody has seen it
	offered, err := a.AskServer(t.Context())
	wantCode(t, err, "")
	if offered.Fingerprint != fingerprint || offered.Host != "127.0.0.1" || offered.KeyType != "ssh-ed25519" || offered.StorageBox {
		t.Errorf("%+v", offered)
	}
	wantCode(t, a.ApproveServer(t.Context(), "SHA256:another"), "other")
	wantCode(t, a.ApproveServer(t.Context(), offered.Fingerprint), "")
	begun, err = a.BegunSetup(t.Context())
	wantNext(t, begun, err, "check")

	_, err = a.CheckPlace(t.Context())
	wantCode(t, err, "key-rejected")
	key, err := a.OwnKey(t.Context())
	wantCode(t, err, "")
	if key.CanInstall || key.User != me.Username {
		t.Errorf("%+v", key)
	}
	wantCode(t, a.InstallKey(t.Context(), "secret"), "other")
	w.write(server.AuthorizedKeys, key.Line+"\n")
	checked, err := a.CheckPlace(t.Context())
	wantCode(t, err, "")
	if checked.HasBackups {
		t.Error("there are backups on a new server")
	}
	code, err := a.NewCode(t.Context())
	wantCode(t, err, "")
	_, err = a.ConfirmCode(t.Context(), code.Code)
	wantCode(t, err, "")
	w.write(filepath.Join(w.docs, "letter"), "dear me")
	w.want(0, words("backup"), "1 new")

	w.moveTo("bo")
	server.Stop()
	a = w.app()
	_, err = a.SetPlace(t.Context(), place)
	wantCode(t, err, "")
	_, err = a.AskServer(t.Context())
	wantCode(t, err, "not-reachable", "does not answer")
}
