// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package atomicfile

func retry(do func() error) error { return do() }
