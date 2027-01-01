// SPDX-License-Identifier: MPL-2.0

// Package elevate starts a program with the rights of an administrator, after Windows has
// asked the person.
package elevate

import "errors"

// ErrRefused means that the person said no, or that nobody answered.
var ErrRefused = errors.New("Windows was not allowed to go on")

// ErrNotSupported is returned on other systems.
var ErrNotSupported = errors.New("only Windows asks for an administrator like this")
