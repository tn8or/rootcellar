// SPDX-License-Identifier: MPL-2.0

package main

import (
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tn8or/rootcellar/desktop/internal/first"
	"github.com/tn8or/rootcellar/desktop/internal/folders"
)

// newFlow returns the pages for the first start.
func (s *shell) newFlow() first.Flow {
	dir, err := ownFolder()
	if err != nil {
		dir = os.TempDir() // where it is soon gone, which only costs the last page
	}
	return first.Flow{Engine: s.engine, Work: &s.acting, Quiet: &s.restarting,
		Choose: s.chooseFile, ChoosePlace: s.chooseTarget,
		Copy:    func(text string) bool { return s.app.Clipboard.SetText(text) },
		Browse:  openPage,
		Restart: s.restartInto, Marker: filepath.Join(dir, "setup-unfinished")}
}

// chooseFile lets the person choose the setup file. It returns "" if they do not choose one.
func (s *shell) chooseFile() (string, error) {
	// No filter, as a file may have got another name on its way.
	return s.choose(s.app.Dialog.OpenFile().SetTitle("Choose the setup file").CanChooseFiles(true).ResolvesAliases(true))
}

// chooseTarget lets the person choose where the backups go.
func (s *shell) chooseTarget() (string, error) {
	return s.choose(s.app.Dialog.OpenFile().SetTitle("Choose where to keep the backups").CanChooseFiles(false).CanChooseDirectories(true).CanCreateDirectories(true).ResolvesAliases(true))
}

// chooseWhat lets the person choose what to back up or to leave out.
func (s *shell) chooseWhat(kind folders.Kind) (string, error) {
	d := s.app.Dialog.OpenFile()
	switch kind {
	case folders.File: // not what an alias leads to, as that is another file
		d = d.SetTitle("Choose a file to exclude").CanChooseFiles(true).ResolvesAliases(false)
	case folders.Item:
		d = d.SetTitle("Choose a folder to exclude").CanChooseFiles(false).CanChooseDirectories(true).ResolvesAliases(false)
	default:
		d = d.SetTitle("Choose a folder to back up").CanChooseFiles(false).CanChooseDirectories(true).CanCreateDirectories(true).ResolvesAliases(true)
	}
	return s.choose(d.ShowHiddenFiles(kind != folders.Folder))
}

// choosePlace lets the person choose where a new folder for what is restored is made.
func (s *shell) choosePlace() (string, error) {
	return s.choose(s.app.Dialog.OpenFile().SetTitle("Choose where to put the files").CanChooseFiles(false).CanChooseDirectories(true).CanCreateDirectories(true).ResolvesAliases(true))
}

// restoreEnded tells a person who may not see the window how it went. It can be behind others.
func (s *shell) restoreEnded(text string) {
	if !s.window.IsVisible() || s.window.IsMinimised() || !s.window.IsFocused() {
		s.notes.send(text)
	}
}

// choose shows the dialog in front of the window.
func (s *shell) choose(d *application.OpenFileDialogStruct) (string, error) {
	path, err := d.AttachToWindow(s.window).PromptForSingleSelection()
	if err != nil && notChosen(err) {
		return "", nil
	}
	return path, err
}
