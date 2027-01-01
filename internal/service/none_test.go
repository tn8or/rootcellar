// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"errors"
	"testing"
)

// On a system without a manager, nothing is installed, and nothing can be.
func TestNotSupported(t *testing.T) {
	m, ctx := None{}, context.Background()
	if status, err := m.Query(); status != (Status{}) || err != nil {
		t.Errorf("%+v, %v", status, err)
	}
	_, install := m.Install(ctx, Job{})
	_, copies := m.Copies("")
	for _, err := range []error{m.Check(), install, m.Uninstall(ctx), m.Start(ctx), m.Stop(ctx), m.Report("", ""), copies} {
		if !errors.Is(err, ErrNotSupported) {
			t.Errorf("got %v", err)
		}
	}
}
