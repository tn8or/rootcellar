// SPDX-License-Identifier: MPL-2.0

//go:build !windows

package service

import (
	"context"
	"os"

	"github.com/tn8or/rootcellar/internal/datadir"
)

// Hosted tells whether the system has started this program as the background job.
func Hosted() bool { return os.Getenv(HostedEnv) == "1" }

// Host runs run as the system wants it, if the system needs that. hosted is false if it
// does not, and then run was not called.
func Host(func(context.Context) int) (code int, hosted bool) { return 0, false }

// ToolsDir returns the folder for restic and what it writes, or "" for the data folder.
func ToolsDir() string { return "" }

// Approval is for Windows.
func Approval() func() (datadir.Approval, error) { return nil }

// Unshared tells whether path is on a drive that only its user can see, and how to write it
// for the background job, if that is known. It is for Windows.
func Unshared(path, user string) (better string, unshared bool) { return "", false }
