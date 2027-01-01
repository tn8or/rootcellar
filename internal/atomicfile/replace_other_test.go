// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package atomicfile

import "testing"

func logTries(*testing.T) {} // as nothing is tried again here
