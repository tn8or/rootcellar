// SPDX-License-Identifier: MPL-2.0

//go:build !darwin && !windows

package awake

import "errors"

func onMains() bool { return true }

func hold() (release func(), err error) {
	return nil, errors.New("not supported on this system")
}
