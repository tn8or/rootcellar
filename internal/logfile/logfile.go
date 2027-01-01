// SPDX-License-Identifier: MPL-2.0

// Package logfile is a log that does not grow without end.
package logfile

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/tn8or/rootcellar/internal/paths"
)

// followLinks is whether the log may be a link. On Windows, the program can have more
// rights than the person who can change the folder of the log.
var followLinks = runtime.GOOS != "windows"

// folder is where the log is. An os.Root is one that never leaves the folder it was opened
// with.
type folder interface {
	OpenFile(name string, flag int, perm os.FileMode) (*os.File, error)
	Rename(from, to string) error
	Close() error
}

// linked is a folder with files that may be links.
type linked string

func (d linked) OpenFile(name string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(filepath.Join(string(d), name), flag, perm)
}

func (d linked) Rename(from, to string) error {
	return os.Rename(filepath.Join(string(d), from), filepath.Join(string(d), to))
}

func (d linked) Close() error { return nil }

type file struct {
	in        folder
	name      string
	max, size int64

	mu sync.Mutex
	f  *os.File // nil after it could not be opened again
}

// Open opens the log at path to write at its end. At max bytes, it becomes
// path+".old", in place of an earlier one, and a new one is begun, so there are never
// more than two files of at most max bytes. A single write is never split, and one
// that is longer than max is cut. If the file cannot be renamed, as when another
// program holds it open on Windows, writing goes on in it, past max, and the next
// write tries again.
func Open(path string, max int64) (io.WriteCloser, error) {
	if followLinks {
		return openIn(linked(filepath.Dir(path)), filepath.Base(path), max)
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	return openIn(root, filepath.Base(path), max)
}

// OpenIn is Open for the file name in an open folder. It does not follow links. The folder
// may be closed after it.
func OpenIn(root *os.Root, name string, max int64) (io.WriteCloser, error) {
	own, err := root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	return openIn(own, name, max)
}

func openIn(in folder, name string, max int64) (io.WriteCloser, error) {
	l := &file{in: in, name: name, max: max}
	if err := l.open(); err != nil {
		in.Close()
		return nil, err
	}
	return l, nil
}

func (l *file) open() error {
	f, err := l.in.OpenFile(l.name, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	err = paths.OneName(f)
	var info os.FileInfo
	if err == nil {
		info, err = f.Stat()
	}
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, info.Size()
	return nil
}

func (l *file) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil && l.size > 0 && l.size+int64(len(p)) > l.max {
		l.f.Close()
		l.f = nil
		// If that fails, the same file goes on, and the next write tries again.
		_ = l.in.Rename(l.name, l.name+".old")
	}
	if l.f == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p[:min(int64(len(p)), l.max)])
	l.size += int64(n)
	if err != nil {
		return n, err
	}
	return len(p), nil
}

func (l *file) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer l.in.Close()
	if l.f == nil {
		return nil
	}
	return l.f.Close()
}
