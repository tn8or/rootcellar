// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"fmt"
	"os"
)

// OneName refuses an open file that has more than one name. The others may be in any
// folder, so whoever made them can have the program change a file that it does not mean to.
func OneName(f *os.File) error {
	n, err := countNames(f)
	if err != nil {
		return err
	}
	if n > 1 {
		return fmt.Errorf("%s is also a file in another folder (a hard link). Delete it", f.Name())
	}
	return nil
}
