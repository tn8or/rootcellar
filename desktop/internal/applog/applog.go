// SPDX-License-Identifier: MPL-2.0

// Package applog is where the app writes what goes wrong in itself. Nobody sees what it writes
// to its standard error, as it has no terminal.
package applog

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/tn8or/rootcellar/internal/logfile"
)

// Name is the name of the file. An earlier one ends with .old.
const Name = "app.log"

// maxSize is enough for what is only warnings and errors.
const maxSize = 200_000

// Start makes folder and a log in it, and lets slog write there and to also. The log has no
// secrets, and no lists of files: whoever logs an error gives one message, and not what was
// done. What it returns closes the file, which the app leaves to its end.
func Start(folder string, also io.Writer) (io.Closer, error) {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return nil, err
	}
	f, err := logfile.Open(filepath.Join(folder, Name), maxSize)
	if err != nil {
		return nil, err
	}
	// The file is first, as a program without a terminal cannot write to the other on Windows.
	slog.SetDefault(New(io.MultiWriter(f, also)))
	return f, nil
}

// New returns a logger that writes what went wrong.
func New(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelWarn}))
}
