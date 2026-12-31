// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package access

import "context"

var probes []string

// OpenSettings does nothing, as no other system has such a page.
func OpenSettings(context.Context) error { return nil }
