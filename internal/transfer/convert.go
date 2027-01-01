// SPDX-License-Identifier: MPL-2.0

package transfer

import (
	"fmt"

	"github.com/tn8or/rootcellar/internal/config"
)

// systems are those that a setup can move between, and their names.
var systems = map[string]string{"darwin": "macOS", "windows": "Windows", "linux": "Linux"}

// ConfigFor returns the text of config.yaml for a computer with the given system, as in
// runtime.GOOS. On the system that b is from, that is the original. On another one,
// the whole home folder replaces the folders and excludes.
func ConfigFor(b Bundle, system string) (text string, err error) {
	if b.System == system {
		return b.Config, nil
	}
	from, knownFrom := systems[b.System]
	to, knownTo := systems[system]
	if !knownFrom || !knownTo {
		return "", fmt.Errorf("a setup from the system %q cannot be used on %q", b.System, system)
	}
	converted, err := config.ForHomeFolder([]byte(b.Config), system)
	if err != nil {
		return "", fmt.Errorf("change the configuration from %s to %s: %w", from, to, err)
	}
	return fmt.Sprintf(`# Made for %s from a setup that was made on %s.
# It backs up the whole home folder, without what the list at the end leaves out.
%s`, to, from, converted), nil
}
