// SPDX-License-Identifier: MPL-2.0

package main

import (
	"errors"
	"os"
	"testing"

	"github.com/tn8or/rootcellar/internal/datadir"
)

// The app must know that a Mac has a Photos library, or it refuses a setup that backs it up.
func TestWindowKnowsPhotos(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir, err := datadir.Default()
	if err != nil {
		t.Fatal(err)
	}
	text := "target: " + t.TempDir() + "/backup\nfolders: [{path: " + t.TempDir() + "}]\nphotos: {enabled: true}\n"
	if err := errors.Join(dir.Create(), os.WriteFile(dir.Config(), []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
	if o, err := newEngine().Overview(t.Context()); err != nil || o.Setup != "unfinished" {
		t.Errorf("%+v, %v", o, err)
	}
}
