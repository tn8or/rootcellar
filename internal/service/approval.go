// SPDX-License-Identifier: MPL-2.0

package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tn8or/rootcellar/internal/atomicfile"
	"github.com/tn8or/rootcellar/internal/datadir"
)

// approvalFile is in the folder with the program, where only administrators can change it.
const approvalFile = "approved.json"

func writeApproval(folder string, a datadir.Approval) error {
	b, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(folder, approvalFile), append(b, '\n'), nil)
}

func readApproval(folder string) (a datadir.Approval, err error) {
	path := filepath.Join(folder, approvalFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return a, errors.New(`no setup is approved for the background job. An administrator must run "rootcellar install"`)
	} else if err != nil {
		return a, err
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return a, fmt.Errorf(`%s is damaged: %w. An administrator must run "rootcellar install"`, path, err)
	}
	return a, nil
}
