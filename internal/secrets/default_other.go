// SPDX-License-Identifier: MPL-2.0

//go:build !darwin

package secrets

// Default returns this system's store, with its files in dir.
func Default(dir string) Store { return InFolder(dir) }
