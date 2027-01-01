// SPDX-License-Identifier: MPL-2.0

package paths

import "os"

// Desktop returns the folder with what is on the Desktop of the person who runs this, or
// their home folder if there is none.
func Desktop() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if found, err := desktop(home); err == nil {
		if info, err := os.Stat(found); err == nil && info.IsDir() {
			return found, nil
		}
	}
	return home, nil
}
