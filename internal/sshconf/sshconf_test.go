// SPDX-License-Identifier: MPL-2.0

package sshconf

import (
	"context"
	"encoding/csv"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

func newSigner(t *testing.T, kind string) ssh.Signer {
	t.Helper()
	signer, err := ssh.NewSignerFromKey(sshtest.NewKey(t, kind))
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEnsureKeyKeepsExisting(t *testing.T) {
	f := Files{Dir: filepath.Join(t.TempDir(), "new")}
	first, err := f.EnsureKey()
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.EnsureKey()
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Errorf("the key changed: %q, then %q", first, second)
	}
	if !strings.HasPrefix(first, "ssh-ed25519 ") || strings.ContainsAny(first, "\r\n") {
		t.Errorf("not one authorized_keys line: %q", first)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(f.Dir, keyFile))
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("mode %o, want 600", mode)
		}
	}
	entries, err := os.ReadDir(f.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("temporary files are left: %v", entries)
	}
}

func TestEnsureKeyKeepsDamagedKey(t *testing.T) {
	f := Files{Dir: t.TempDir()}
	path := filepath.Join(f.Dir, keyFile)
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EnsureKey(); err == nil {
		t.Error("no error for a damaged key")
	}
	if got := read(t, path); got != "damaged" {
		t.Errorf("the key was replaced by %q", got)
	}
}

func TestSetPrivateKey(t *testing.T) {
	from := Files{Dir: t.TempDir()}
	if key, err := from.PrivateKey(); err == nil {
		t.Errorf("PrivateKey without a key: %q", key)
	}
	public, err := from.EnsureKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := from.PrivateKey()
	if err != nil {
		t.Fatal(err)
	}

	to := Files{Dir: filepath.Join(t.TempDir(), "new")}
	path := filepath.Join(to.Dir, keyFile)
	for _, when := range []string{"first", "again"} {
		if err := to.SetPrivateKey(key); err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		if got, err := to.EnsureKey(); err != nil || got != public {
			t.Errorf("%s: public key %q, %v, want %q", when, got, err, public)
		}
		if info, err := os.Stat(path); err != nil {
			t.Error(err)
		} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, want 0600", when, info.Mode())
		}
	}

	other := Files{Dir: t.TempDir()}
	if _, err := other.EnsureKey(); err != nil {
		t.Fatal(err)
	}
	otherKey, err := other.PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	for name, refused := range map[string]string{"another key": otherKey, "no key": "", "damaged": key[:len(key)/2]} {
		if err := to.SetPrivateKey(refused); err == nil {
			t.Errorf("%s: no error", name)
		}
		if got := read(t, path); got != key {
			t.Errorf("%s: the key was replaced", name)
		}
	}

	empty := Files{Dir: t.TempDir()}
	if err := empty.SetPrivateKey("damaged"); err == nil {
		t.Error("a damaged key: no error")
	}
	if entries, err := os.ReadDir(empty.Dir); err != nil || len(entries) != 0 {
		t.Errorf("a damaged key left %v, %v", entries, err)
	}

	// A key that cannot be read may still be somebody's only one.
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := to.SetPrivateKey(key); err == nil || read(t, path) != "damaged" {
		t.Errorf("a damaged key that is there was replaced, error %v", err)
	}
}

func TestRemove(t *testing.T) {
	f := Files{Dir: t.TempDir()}
	if _, err := f.EnsureKey(); err != nil {
		t.Fatal(err)
	}
	private, err := f.PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	newKey := func() ssh.PublicKey {
		signer, err := ssh.NewSignerFromKey(sshtest.NewKey(t, "ed25519"))
		if err != nil {
			t.Fatal(err)
		}
		return signer.PublicKey()
	}
	target := config.Target{User: "me", Host: "example.com", Port: 23, Path: "x"}
	server, other := newKey(), newKey()
	if err := errors.Join(f.Pin("example.com", 23, server), f.Pin("example.com", 22, other), f.WriteConfig(target),
		os.WriteFile(filepath.Join(f.Dir, "mine"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	// Another key, of this computer or the server, is somebody else's.
	if err := f.Remove(target, "another", other); err != nil {
		t.Fatal(err)
	}
	if got, err := f.PrivateKey(); err != nil || got != private {
		t.Errorf("the private key is %q, %v", got, err)
	}
	if got, err := f.PinnedKey("example.com", 23); err != nil || got == nil {
		t.Errorf("pinned %v, %v", got, err)
	}
	for range 2 { // the second time, there is nothing to remove
		if err := f.Remove(target, private, server); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(f.Dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != "known_hosts" || entries[1].Name() != "mine" {
		t.Errorf("left: %v, %v", entries, err)
	}
	if got, err := f.PinnedKey("example.com", 23); err != nil || got != nil {
		t.Errorf("pinned %v, %v", got, err)
	}
	if got, err := f.PinnedKey("example.com", 22); err != nil || got == nil {
		t.Errorf("the other server: %v, %v", got, err)
	}
}

// serve accepts connections and hands each to handle.
func serve(t *testing.T, handle func(net.Conn)) (port int) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				handle(c)
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

func TestFetchHostKey(t *testing.T) {
	signers := map[string]ssh.Signer{"ed25519": newSigner(t, "ed25519"), "ecdsa": newSigner(t, "ecdsa"), "rsa": newSigner(t, "rsa")}
	for name, tt := range map[string]struct {
		offered []string
		want    string
	}{
		"prefers ed25519": {[]string{"rsa", "ecdsa", "ed25519"}, "ed25519"},
		"ecdsa":           {[]string{"ecdsa"}, "ecdsa"},
		"rsa":             {[]string{"rsa"}, "rsa"},
	} {
		t.Run(name, func(t *testing.T) {
			authTried := make(chan bool, 1)
			port := serve(t, func(c net.Conn) {
				tried := false
				cfg := &ssh.ServerConfig{
					NoClientAuth:    true,
					AuthLogCallback: func(ssh.ConnMetadata, string, error) { tried = true },
				}
				for _, kind := range tt.offered {
					cfg.AddHostKey(signers[kind])
				}
				ssh.NewServerConn(c, cfg)
				authTried <- tried
			})

			key, fingerprint, err := FetchHostKey(t.Context(), "127.0.0.1", port)
			if err != nil {
				t.Fatal(err)
			}
			want := signers[tt.want].PublicKey()
			if string(key.Marshal()) != string(want.Marshal()) {
				t.Errorf("got a %s key, want %s", key.Type(), want.Type())
			}
			if fingerprint != ssh.FingerprintSHA256(want) {
				t.Errorf("fingerprint %q", fingerprint)
			}
			if <-authTried {
				t.Error("tried to log in")
			}
		})
	}
}

func TestFetchHostKeyCancelledDuringHandshake(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	port := serve(t, func(net.Conn) { <-release }) // never says anything

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := FetchHostKey(ctx, "127.0.0.1", port)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not stop")
	}
}

func TestPinReplacesEntryForHost(t *testing.T) {
	f := Files{Dir: t.TempDir()}
	old, other, pinned := newSigner(t, "ecdsa").PublicKey(), newSigner(t, "ed25519").PublicKey(), newSigner(t, "ed25519").PublicKey()
	for _, pin := range []struct {
		host string
		port int
		key  ssh.PublicKey
	}{
		{"nas.example", 22, old},
		{"nas.example", 2222, other},
		{"NAS.example", 22, pinned},
	} {
		if err := f.Pin(pin.host, pin.port, pin.key); err != nil {
			t.Fatal(err)
		}
	}
	line := func(host string, key ssh.PublicKey) string {
		return host + " " + strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))) + "\n"
	}
	want := line("[nas.example]:2222", other) + line("nas.example", pinned)
	if got := read(t, filepath.Join(f.Dir, knownHostsFile)); got != want {
		t.Errorf("got:\n%swant:\n%s", got, want)
	}
}

func TestWriteConfig(t *testing.T) {
	for kind, algorithms := range map[string]string{
		"ed25519": "ssh-ed25519",
		"ecdsa":   "ecdsa-sha2-nistp256",
		"rsa":     "rsa-sha2-512,rsa-sha2-256",
	} {
		t.Run(kind, func(t *testing.T) {
			f := Files{Dir: filepath.Join(t.TempDir(), "100% sure")}
			target := config.Target{User: "u1", Host: "NAS.example", Port: 2222, Path: "backup"}
			if err := f.Pin(target.Host, target.Port, newSigner(t, kind).PublicKey()); err != nil {
				t.Fatal(err)
			}
			if err := f.WriteConfig(target); err != nil {
				t.Fatal(err)
			}
			dir := strings.ReplaceAll(filepath.ToSlash(f.Dir), "%", "%%")
			want := `Host rootcellar
  HostName nas.example
  Port 2222
  User u1
  IdentityFile "` + dir + `/id_ed25519"
  UserKnownHostsFile "` + dir + `/known_hosts"
  GlobalKnownHostsFile none
  HostKeyAlgorithms ` + algorithms + `
  IdentitiesOnly yes
  StrictHostKeyChecking yes
  BatchMode yes
  ConnectTimeout 30
  ServerAliveInterval 30
  ServerAliveCountMax 4
`
			if got := read(t, filepath.Join(f.Dir, configFile)); got != want {
				t.Errorf("got:\n%swant:\n%s", got, want)
			}
		})
	}
}

func TestWriteConfigNeedsPinnedKey(t *testing.T) {
	f := Files{Dir: t.TempDir()}
	if err := f.Pin("nas.example", 22, newSigner(t, "ed25519").PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err := f.WriteConfig(config.Target{User: "u", Host: "nas.example", Port: 2222, Path: "p"}); err == nil {
		t.Error("no error although no key is pinned for the port")
	}
}

func TestWriteConfigRefusesQuoteInFolder(t *testing.T) {
	// Not created on disk, as Windows does not allow the name.
	f := Files{Dir: filepath.Join(t.TempDir(), `a"b`)}
	if err := f.WriteConfig(config.Target{User: "u", Host: "h", Port: 22, Path: "p"}); err == nil || !strings.Contains(err.Error(), "quote") {
		t.Errorf("got %v", err)
	}
}

func TestResticArgs(t *testing.T) {
	f := Files{Dir: filepath.Join(t.TempDir(), "O'Neil, App Support")}
	args := f.ResticArgs()
	if len(args) != 2 || args[0] != "-o" {
		t.Fatalf("got %q", args)
	}
	fields, err := csv.NewReader(strings.NewReader(args[1])).Read()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`sftp.args=-F "` + filepath.ToSlash(f.Dir) + `/ssh_config" -E "` + filepath.ToSlash(f.LogPath()) + `"`}
	if !slices.Equal(fields, want) {
		t.Errorf("got %q, want %q", fields, want)
	}
}

func TestLogPath(t *testing.T) {
	dir := t.TempDir()
	if got, want := (Files{Dir: dir}).LogPath(), filepath.Join(dir, "ssh.log"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRepoURL(t *testing.T) {
	local := filepath.Join(t.TempDir(), "repo")
	for want, target := range map[string]config.Target{
		"sftp:rootcellar:backup/repo": {User: "u", Host: "h", Port: 22, Path: "backup/repo"},
		"sftp:rootcellar:/srv/repo":   {User: "u", Host: "h", Port: 22, Path: "/srv/repo"},
		local:                         {Path: local},
	} {
		if got := RepoURL(target); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestPinnedKey(t *testing.T) {
	f := Files{Dir: t.TempDir()}
	if key, err := f.PinnedKey("example.com", 23); key != nil || err != nil {
		t.Errorf("before: %v, %v", key, err)
	}
	want := newSigner(t, "rsa").PublicKey()
	for port, key := range map[int]ssh.PublicKey{22: newSigner(t, "ed25519").PublicKey(), 23: want} {
		if err := f.Pin("example.com", port, key); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.PinnedKey("Example.com", 23)
	if err != nil || got == nil || ssh.FingerprintSHA256(got) != ssh.FingerprintSHA256(want) {
		t.Errorf("got %v, %v", got, err)
	}
}

// Another copy of the program may be reading the file.
func TestWriteConfigLeavesSameFile(t *testing.T) {
	f := Files{Dir: t.TempDir()}
	target := config.Target{User: "u12345", Host: "example.com", Port: 23, Path: "backup"}
	if err := f.Pin(target.Host, target.Port, newSigner(t, "ed25519").PublicKey()); err != nil {
		t.Fatal(err)
	}
	write := func() os.FileInfo {
		t.Helper()
		if err := f.WriteConfig(target); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(f.path(configFile))
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	first := write()
	if !os.SameFile(first, write()) {
		t.Error("the file was replaced by the same content")
	}
	target.User = "u12345-sub1"
	write()
	if !strings.Contains(read(t, f.path(configFile)), "User u12345-sub1\n") {
		t.Error("the file was not replaced by other content")
	}
}

func TestTag(t *testing.T) {
	dir := t.TempDir()
	usual, own := Files{Dir: dir}, Files{Dir: dir, Tag: "1"}
	if usual.LogPath() == own.LogPath() || filepath.Base(own.LogPath()) != "ssh-1.log" {
		t.Errorf("logs %s and %s", usual.LogPath(), own.LogPath())
	}
	if args := strings.Join(own.ResticArgs(), " "); !strings.Contains(args, "/ssh-1.log") || !strings.Contains(args, "/ssh_config-1") {
		t.Errorf("arguments %s", args)
	}
	target := config.Target{User: "u12345", Host: "example.com", Port: 23, Path: "backup"}
	if err := usual.Pin(target.Host, target.Port, newSigner(t, "ed25519").PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(usual.WriteConfig(target), own.WriteConfig(target), os.WriteFile(own.LogPath(), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	usual.RemoveTagged()
	own.RemoveTagged()
	files, _ := filepath.Glob(filepath.Join(dir, "*"))
	if want := []string{usual.path(knownHostsFile), usual.path(configFile)}; !slices.Equal(files, want) {
		t.Errorf("left %q, want %q", files, want)
	}
}

// ssh refuses a key that others can read, which looks like a rejected login.
func TestKeyPermissionsAreRepaired(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the mode does not limit access")
	}
	f := Files{Dir: t.TempDir()}
	if _, err := f.EnsureKey(); err != nil {
		t.Fatal(err)
	}
	if err := f.Pin("h", 22, newSigner(t, "ed25519").PublicKey()); err != nil {
		t.Fatal(err)
	}
	for name, use := range map[string]func() error{
		"EnsureKey":   func() error { _, err := f.EnsureKey(); return err },
		"WriteConfig": func() error { return f.WriteConfig(config.Target{User: "u", Host: "h", Port: 22, Path: "p"}) },
	} {
		if err := os.Chmod(f.path(keyFile), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := use(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if info, err := os.Stat(f.path(keyFile)); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v", name, info.Mode(), err)
		}
	}
}
