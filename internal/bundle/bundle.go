// SPDX-License-Identifier: MPL-2.0

// Package bundle gets the version of restic that Rootcellar is made for, and
// makes sure that it is the real one.
package bundle

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

const (
	maxArchive = 50 << 20  // bytes; the real ones are about 11 MB
	maxProgram = 100 << 20 // and about 32 MB unpacked

	downloadTimeout = 15 * time.Minute // enough at 100 kbit/s
)

// Ensure returns the path of restic in dir. It downloads the official release if
// the program is missing or is not exactly the one we know, which is looked at
// every time.
func Ensure(ctx context.Context, dir string) (path string, err error) {
	system := runtime.GOOS + "_" + runtime.GOARCH
	a, ok := assets[system]
	if !ok {
		return "", fmt.Errorf("there is no restic for %s", system)
	}
	return release{url: releaseURL, asset: a, timeout: downloadTimeout}.ensure(ctx, dir)
}

// release is where the program comes from.
type release struct {
	url     string // of the folder with the asset
	asset   asset
	timeout time.Duration
}

func (r release) ensure(ctx context.Context, dir string) (string, error) {
	path := filepath.Join(dir, "restic-"+Version)
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	switch got, err := fileSum(path); {
	case err == nil && got == r.asset.programSum:
		return path, nil
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	if err := r.install(ctx, path); err != nil {
		return "", fmt.Errorf("get restic from %s: %w", r.url+r.asset.name, err)
	}
	return path, nil
}

// install downloads the archive and puts the program in path.
func (r release) install(ctx context.Context, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	archive, err := os.CreateTemp(filepath.Dir(path), "download-*")
	if err != nil {
		return err
	}
	defer func() {
		archive.Close()
		os.Remove(archive.Name())
	}()
	size, err := r.download(ctx, archive)
	if err != nil {
		return err
	}
	program, err := r.unpack(archive, size)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(program); hex.EncodeToString(sum[:]) != r.asset.programSum {
		return errors.New("the program in the archive has the wrong checksum")
	}
	return atomicfile.Write(path, program, func(tmp string) error {
		if err := os.Chmod(tmp, 0o700); err != nil {
			return err
		}
		return atomicfile.UserAndAdministrators(tmp)
	})
}

// download writes the archive to w, and returns its size if its checksum is right.
func (r release) download(ctx context.Context, w io.Writer) (size int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url+r.asset.name, nil)
	if err != nil {
		return 0, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("the server answers %s", resp.Status)
	}
	hash := sha256.New()
	size, err = io.Copy(io.MultiWriter(w, hash), io.LimitReader(resp.Body, maxArchive+1))
	if err != nil {
		return 0, err
	}
	if size > maxArchive {
		return 0, errors.New("the archive is too large")
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != r.asset.archiveSum {
		return 0, fmt.Errorf("the archive has the checksum %s, not %s", got, r.asset.archiveSum)
	}
	return size, nil
}

// unpack returns the only file in the archive.
func (r release) unpack(archive io.ReaderAt, size int64) ([]byte, error) {
	if !strings.HasSuffix(r.asset.name, ".zip") {
		return readProgram(bzip2.NewReader(io.NewSectionReader(archive, 0, size)))
	}
	z, err := zip.NewReader(archive, size)
	if err != nil {
		return nil, err
	}
	if len(z.File) != 1 {
		return nil, fmt.Errorf("the archive has %d files, not 1", len(z.File))
	}
	f, err := z.File[0].Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readProgram(f)
}

func readProgram(r io.Reader) ([]byte, error) {
	var b bytes.Buffer
	if n, err := io.Copy(&b, io.LimitReader(r, maxProgram+1)); err != nil {
		return nil, err
	} else if n > maxProgram {
		return nil, errors.New("the program is too large")
	}
	return b.Bytes(), nil
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
