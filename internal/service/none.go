// SPDX-License-Identifier: MPL-2.0

package service

import "context"

// None is the Manager of a system without one. Nothing is installed there.
type None struct{}

func (None) Check() error                                    { return ErrNotSupported }
func (None) Install(context.Context, Job) (Installed, error) { return Installed{}, ErrNotSupported }
func (None) Uninstall(context.Context) error                 { return ErrNotSupported }
func (None) Start(context.Context) error                     { return ErrNotSupported }
func (None) Stop(context.Context) error                      { return ErrNotSupported }
func (None) Query() (Status, error)                          { return Status{}, nil }
func (None) Copies(string) (Copies, error)                   { return Copies{}, ErrNotSupported }
