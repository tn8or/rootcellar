// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"io/fs"
	"syscall"
	"time"
)

// onlyInCloud is the flag SF_DATALESS, of a file that macOS would have to fetch.
const onlyInCloud = 0x40000000

// changeTime returns when the file or its metadata last changed. It does not for a file that
// is only in the cloud, so that nothing reads it to compare it.
func changeTime(info fs.FileInfo) (time.Time, bool) {
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok || s.Flags&onlyInCloud != 0 {
		return time.Time{}, false
	}
	return time.Unix(s.Ctimespec.Unix()), true
}
