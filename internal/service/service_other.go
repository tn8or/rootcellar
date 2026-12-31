// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package service

import "context"

// New returns the Manager of this system.
func New() Manager { return none{} }

// none is the Manager of a system without one. Nothing is installed there.
type none struct{}

func (none) Check() error                                    { return ErrNotSupported }
func (none) Install(context.Context, Job) (Installed, error) { return Installed{}, ErrNotSupported }
func (none) Uninstall(context.Context) error                 { return ErrNotSupported }
func (none) Start(context.Context) error                     { return ErrNotSupported }
func (none) Stop(context.Context) error                      { return ErrNotSupported }
func (none) Query() (Status, error)                          { return Status{}, nil }
