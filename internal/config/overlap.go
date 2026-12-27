// SPDX-License-Identifier: MPL-2.0

package config

import (
	"fmt"

	"github.com/tn8or/rootcellar/internal/paths"
)

// checkOverlap refuses a local target in a folder that is backed up, as each backup
// would then hold the ones before, and the other way around.
func (c *Config) checkOverlap() error {
	if c.Target.Host != "" {
		return nil
	}
	target := paths.Resolve(c.Target.Path)
	for i, f := range c.Folders {
		folder := paths.Resolve(f.Path)
		if _, inside := paths.Rel(folder, target); inside {
			return fmt.Errorf("target: %s must not be inside %s, which is backed up", c.Target.Path, f.Path)
		}
		if _, inside := paths.Rel(target, folder); inside {
			return fmt.Errorf("folders[%d].path: %s must not be inside the target %s", i, f.Path, c.Target.Path)
		}
	}
	return nil
}
