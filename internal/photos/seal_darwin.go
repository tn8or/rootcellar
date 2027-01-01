// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"fmt"
	"os/exec"
	"strings"
)

// seal makes the files unreadable. With mode 0 instead, restic could not read their extended
// attributes either, and every backup would end with an error. The paths must be full ones, as
// chmod takes "--" after the rule for a file.
func seal(paths []string) error {
	args := append([]string{"+a", "everyone deny read"}, paths...)
	if out, err := exec.Command("/bin/chmod", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("the placeholders could not be closed for reading: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
