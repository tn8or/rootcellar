// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"path/filepath"

	"github.com/tn8or/rootcellar/desktop/internal/first"
)

// newFlow returns the pages for the first start.
func (s *shell) newFlow() first.Flow {
	dir, err := ownFolder()
	if err != nil {
		dir = os.TempDir() // where it is soon gone, which only costs the last page
	}
	return first.Flow{Engine: s.engine, Work: &s.acting, Quiet: &s.restarting,
		Choose: s.chooseFile, Restart: s.restartInto, Marker: filepath.Join(dir, "setup-unfinished")}
}

// chooseFile shows the system's dialog in front of the window. It returns "" if the person
// does not choose one.
func (s *shell) chooseFile() (string, error) {
	// No filter, as a file may have got another name on its way.
	path, err := s.app.Dialog.OpenFile().SetTitle("Choose the setup file").CanChooseFiles(true).
		ResolvesAliases(true).AttachToWindow(s.window).PromptForSingleSelection()
	if err != nil && notChosen(err) {
		return "", nil
	}
	return path, err
}
