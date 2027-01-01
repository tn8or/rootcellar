// SPDX-License-Identifier: MPL-2.0

//go:build !windows && !darwin

package paths

import "errors"

func moveExclusive(string, string) error { return errors.ErrUnsupported }
