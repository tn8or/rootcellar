// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows/svc"

	"github.com/tn8or/rootcellar/internal/datadir"
)

// Hosted tells whether the system has started this program as the background job.
var Hosted = sync.OnceValue(func() bool {
	service, err := svc.IsWindowsService()
	return err == nil && service
})

// ToolsDir returns the folder for restic and what it writes, or "" for the data folder. The
// service must not run a program that others can change, or write where they can put a
// link to another place.
func ToolsDir() string {
	if !Hosted() {
		return ""
	}
	program, err := os.Executable()
	if err != nil {
		panic(err) // there is no other safe folder
	}
	return filepath.Dir(program)
}

// Approval returns how the service reads which data folder an administrator has approved for
// it, or nil if this program is not the service.
func Approval() func() (datadir.Approval, error) {
	folder := ToolsDir()
	if folder == "" {
		return nil
	}
	return func() (datadir.Approval, error) { return readApproval(folder) }
}

// Host runs run as the system wants it, if the system needs that. hosted is false if it
// does not, and then run was not called.
func Host(run func(context.Context) int) (code int, hosted bool) {
	if !Hosted() {
		return 0, false
	}
	if err := svc.Run(serviceName, host{run: run, again: restartAfter, beat: 3 * time.Second}); err != nil {
		return 1, true
	}
	return 0, true
}

// host is the service as Windows sees it.
type host struct {
	run   func(context.Context) int
	again time.Duration // the wait after a failure
	beat  time.Duration // between the signs of life while it stops
}

// Execute runs until Windows asks it to stop. After a failure, it runs again. Windows could
// do that too, and does after a crash, but could not be told to stop meanwhile.
func (h host) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (specific bool, code uint32) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for ctx.Err() == nil && h.run(ctx) != 0 {
			_ = pause(ctx, h.again)
		}
	}()
	now := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPreShutdown}
	status <- now
	beat := time.NewTicker(h.beat)
	defer beat.Stop()
	for {
		select {
		case <-ended:
			return false, 0
		case r := <-requests:
			// PreShutdown comes before Shutdown, and gives more time.
			if r.Cmd == svc.Stop || r.Cmd == svc.Shutdown || r.Cmd == svc.PreShutdown {
				stop()
				now = svc.Status{State: svc.StopPending, WaitHint: uint32(10 * h.beat / time.Millisecond)}
			}
			status <- now
		case <-beat.C:
			if now.State == svc.StopPending {
				now.CheckPoint++ // or Windows takes it for dead
				status <- now
			}
		}
	}
}
