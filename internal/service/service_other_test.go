// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package service

import (
	"context"
	"errors"
	"testing"
)

// Without a manager for the system, nothing is installed, and nothing can be.
func TestNotSupported(t *testing.T) {
	m, ctx := New(), context.Background()
	if status, err := m.Query(); status != (Status{}) || err != nil {
		t.Errorf("%+v, %v", status, err)
	}
	_, install := m.Install(ctx, Job{})
	for _, err := range []error{m.Check(), install, m.Uninstall(ctx), m.Start(ctx), m.Stop(ctx)} {
		if !errors.Is(err, ErrNotSupported) {
			t.Errorf("got %v", err)
		}
	}
}
