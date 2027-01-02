// SPDX-License-Identifier: MPL-2.0

package main

import "os/exec"

// fromDesktop is for Windows.
func fromDesktop(cmd *exec.Cmd) *exec.Cmd { return cmd }
