// SPDX-License-Identifier: MPL-2.0

package bundle

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

const program = "a small program\n"

// bzipped is program, as the standard library cannot compress with bzip2.
const bzipped = "QlpoOTFBWSZTWec7ckwAAAHRgAAQQAAghtgAIAAxADAgaaZBOANEx2J9fi7kinChIc525Jg="

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func bz2Archive(t *testing.T) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(bzipped)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func zipArchive(t *testing.T, names ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, name := range names {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(program))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// serve returns a release with one archive, which says that it has the content
// want, and counts the downloads.
func serve(t *testing.T, name string, want, content []byte) (r release, downloads *int) {
	t.Helper()
	downloads = new(int)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		*downloads++
		if req.URL.Path != "/"+name {
			http.NotFound(w, req)
			return
		}
		w.Write(content)
	}))
	t.Cleanup(s.Close)
	return release{url: s.URL + "/", asset: asset{name, sum(want), sum([]byte(program))}, timeout: time.Minute}, downloads
}

func wantEmpty(t *testing.T, dir string) {
	t.Helper()
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("files are left: %v", entries)
	}
}

func TestEnsureRejectsBadChecksum(t *testing.T) {
	good := bz2Archive(t)
	r, _ := serve(t, "r.bz2", good, append(bytes.Clone(good), 0))
	dir := t.TempDir()
	path, err := r.ensure(t.Context(), dir)
	if err == nil || path != "" || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("got %q, %v", path, err)
	}
	wantEmpty(t, dir)
}

func TestEnsure(t *testing.T) {
	for name, archive := range map[string][]byte{
		"r.bz2": bz2Archive(t),
		"r.zip": zipArchive(t, "restic.exe"),
	} {
		t.Run(name, func(t *testing.T) {
			r, downloads := serve(t, name, archive, archive)
			dir := filepath.Join(t.TempDir(), "new folder")
			want := func(n int) string {
				t.Helper()
				path, err := r.ensure(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(path); err != nil || string(b) != program {
					t.Errorf("the program is %q, %v", b, err)
				}
				if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
					t.Errorf("mode %v, %v", info.Mode(), err)
				}
				if entries, _ := os.ReadDir(dir); len(entries) != 1 {
					t.Errorf("the folder has %v", entries)
				}
				if *downloads != n {
					t.Errorf("%d downloads, want %d", *downloads, n)
				}
				return path
			}
			path := want(1)
			want(1) // it is there
			if err := os.WriteFile(path, []byte("something else"), 0o700); err != nil {
				t.Fatal(err)
			}
			want(2)
		})
	}
}

func TestEnsureFails(t *testing.T) {
	archive := bz2Archive(t)
	twoFiles := zipArchive(t, "a.exe", "b.exe")
	huge := make([]byte, maxArchive+1)
	for name, change := range map[string]func(r *release){
		"other program":      func(r *release) { r.asset.programSum = sum(nil) },
		"not there":          func(r *release) { r.asset.name = "other.bz2" },
		"no such server":     func(r *release) { r.url = "http://127.0.0.1:1/" },
		"not the right type": func(r *release) { *r, _ = serve(t, "r.zip", archive, archive) },
		"two files":          func(r *release) { *r, _ = serve(t, "r.zip", twoFiles, twoFiles) },
		"too large":          func(r *release) { *r, _ = serve(t, "r.bz2", huge, huge) },
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := serve(t, "r.bz2", archive, archive)
			change(&r)
			dir := t.TempDir()
			if path, err := r.ensure(t.Context(), dir); err == nil || path != "" {
				t.Errorf("got %q, %v", path, err)
			}
			wantEmpty(t, dir)
		})
	}
}

func TestEnsureStopsWaiting(t *testing.T) {
	release := release{asset: asset{name: "r.bz2"}, timeout: 50 * time.Millisecond}
	end := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("a"))
		w.(http.Flusher).Flush()
		<-end
	}))
	defer s.Close()
	defer close(end)
	release.url = s.URL + "/"
	dir := t.TempDir()
	if _, err := release.ensure(t.Context(), dir); err == nil {
		t.Error("no error from a server that stops in the middle")
	}
	release.timeout = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := release.ensure(ctx, dir); err == nil {
		t.Error("no error when the context ends")
	}
	wantEmpty(t, dir)
}

func TestAssets(t *testing.T) {
	hash := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, system := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64", "windows_amd64", "windows_arm64"} {
		a := assets[system]
		if a.name == "" || !hash.MatchString(a.archiveSum) || !hash.MatchString(a.programSum) || a.archiveSum == a.programSum {
			t.Errorf("%s: %+v", system, a)
		}
	}
	// CI and the developers use the restic that is pinned here.
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		t.Skip("RESTIC_BIN is not set")
	}
	b, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := assets[runtime.GOOS+"_"+runtime.GOARCH]; ok && sum(b) != a.programSum {
		t.Errorf("RESTIC_BIN has the checksum %s, want %s", sum(b), a.programSum)
	}
}
