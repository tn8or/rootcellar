// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package atomicfile

import "os"

func replace(from, to string) error { return os.Rename(from, to) }

func read(path string) ([]byte, error) { return os.ReadFile(path) }
