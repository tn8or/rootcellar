// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package elevate

import "context"

// Run returns ErrNotSupported.
func Run(context.Context, string, []string) (code int, err error) { return 0, ErrNotSupported }
