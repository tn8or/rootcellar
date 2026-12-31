// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package paths

import (
	"os"
	"syscall"
)

func countNames(f *os.File) (uint32, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if s, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint32(s.Nlink), nil
	}
	return 1, nil
}
