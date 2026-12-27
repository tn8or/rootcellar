// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package secrets

import "testing"

func testStore(t *testing.T) Store { return Default(t.TempDir()) }
