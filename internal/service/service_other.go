// SPDX-License-Identifier: MPL-2.0

//go:build !darwin && !windows

package service

// New returns the Manager of this system.
func New() Manager { return None{} }
