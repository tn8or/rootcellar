// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"errors"
)

// ErrNotSupported is returned where Rootcellar cannot run in the background.
var ErrNotSupported = errors.New("running in the background is not available on this system yet")

// New returns the Manager of this system.
func New() Manager { return none{} }

// none is the Manager of a system without one. Nothing is installed there.
type none struct{}

func (none) Check() error                                 { return ErrNotSupported }
func (none) Install(context.Context, Job) (string, error) { return "", ErrNotSupported }
func (none) Uninstall(context.Context) error              { return ErrNotSupported }
func (none) Start(context.Context) error                  { return ErrNotSupported }
func (none) Stop(context.Context) error                   { return ErrNotSupported }
func (none) Query() (Status, error)                       { return Status{}, nil }
