// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"io/fs"
	"syscall"
	"time"
)

// changeTime returns when the file or its metadata last changed.
func changeTime(info fs.FileInfo) (time.Time, bool) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(s.Ctimespec.Unix()), true
}
