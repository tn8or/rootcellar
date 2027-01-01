// SPDX-License-Identifier: MPL-2.0

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// reportFile tells the window why an install that ran as an administrator failed. It is in
// the folder with the program. Everybody can read it, and only administrators can write
// there, so nobody can put a link in its place to make an administrator write elsewhere, or
// a text of their own in the window.
const reportFile = "last-install.json"

type report struct {
	ID   string `json:"id"` // of the install that the window has started, as an older file may be there
	Text string `json:"text"`
}

func (w winService) Report(id, text string) error {
	if err := w.Check(); err != nil {
		return err
	}
	b, err := json.Marshal(report{id, text})
	if err != nil {
		return err
	}
	if err := w.makeFolder(w.folder); err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(w.folder, reportFile), b, nil)
}

func (w winService) Reported(id string) (string, error) {
	path := filepath.Join(w.folder, reportFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var r report
	if err := json.Unmarshal(b, &r); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if id == "" || r.ID != id {
		return "", errors.New("the last install has reported nothing")
	}
	return r.Text, nil
}

// On a Mac, the window installs by itself, as it needs no other rights.

func (a launchAgent) Report(string, string) error     { return ErrNotSupported }
func (a launchAgent) Reported(string) (string, error) { return "", ErrNotSupported }

// Report returns ErrNotSupported, and so does Reported.
func (None) Report(string, string) error     { return ErrNotSupported }
func (None) Reported(string) (string, error) { return "", ErrNotSupported }
