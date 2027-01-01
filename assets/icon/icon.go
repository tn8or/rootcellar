// SPDX-License-Identifier: MPL-2.0

// Package icon has the icon files for the desktop app.
package icon

import _ "embed"

var (
	//go:embed icon.svg
	App []byte // SVG
	//go:embed tray-black.png
	TrayBlack []byte
	//go:embed tray-white.png
	TrayWhite []byte
)
