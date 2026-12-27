// SPDX-License-Identifier: MPL-2.0

//go:build !linux && !darwin

package engine

import (
	"io/fs"
	"time"
)

// changeTime returns false, as the change time is not known here.
func changeTime(fs.FileInfo) (time.Time, bool) { return time.Time{}, false }
