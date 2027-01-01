// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"fmt"

	"github.com/tn8or/rootcellar/internal/datadir"
)

// restartJob stops and starts the background job, or starts one that is stopped. It changes
// nothing if the configuration cannot be used, as the job would then end its backups.
func (c *call) restartJob() error {
	other, err := c.installedJob()
	if err != nil {
		return err
	}
	dir := c.dir
	if other != "" {
		dir = datadir.Dir(other)
	} else if _, err := c.loadSetUp(); err != nil {
		return fmt.Errorf("%w. Rootcellar was not restarted. If it runs, it goes on with the configuration it has", err)
	}
	if holder, held := dir.Holder(); held && holder.Command == "run" && !holder.Hosted {
		return c.inTheWay(&holder, "restart")
	}
	if err := c.Service.Stop(c.ctx); err != nil {
		return c.startAgain(true, err) // it may have stopped all the same
	}
	if err := c.Service.Start(context.WithoutCancel(c.ctx)); err != nil {
		return fmt.Errorf("Rootcellar was stopped, but did not start again: %w. No backups are made until this is solved", err)
	}
	if other != "" {
		c.say("Rootcellar is started again in the background. It backs up another setup than this one, with the data folder\n\n  %s\n\nSee how it goes with\n\n  rootcellar status --data-dir %s", other, quoted(other))
		return nil
	}
	c.say(`Rootcellar is started again in the background. "rootcellar status" shows how it goes.`)
	return nil
}
