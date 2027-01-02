// SPDX-License-Identifier: MPL-2.0

package config

import "fmt"

// HistorySetting returns the setting history, as YAML with a comment, for a new
// configuration. Less than 0 means the default.
func HistorySetting(keep int) string {
	if keep < 0 {
		keep = defaultHistory
	}
	return fmt.Sprintf(`# How many backups of each folder the history tells about, with the files that could not
# be read. 0 turns it off. It has nothing to do with how long the backups are kept.
history: %d
`, keep)
}
