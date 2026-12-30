// SPDX-License-Identifier: MPL-2.0

package engine

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/restic"
)

// The computer is kept awake while restic works, and for a while after a backup was cut
// off, or it could go to sleep before the next attempt.
func TestKeepsAwake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, every4h("/a"))
		b.now = time.Now()
		b.maintained()
		b.Now = time.Now
		awake, during := false, []bool{}
		b.KeepAwake = func(want bool) { awake = want }
		b.repo.during = func(string) {
			time.Sleep(90 * time.Second)
			during = append(during, awake)
		}
		b.repo.errs["backup /a"] = failure(restic.Offline)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error)
		go func() { done <- b.Run(ctx) }()
		at := func(d time.Duration, want bool) {
			t.Helper()
			time.Sleep(d)
			synctest.Wait()
			if awake != want {
				t.Errorf("awake %v, want %v", awake, want)
			}
		}
		at(3*time.Minute, true)  // waits after the first failure
		at(20*time.Minute, true) // and after the second
		at(3*time.Hour, false)   // it seems to stay offline
		delete(b.repo.errs, "backup /a")
		at(20*time.Minute, false) // it has succeeded
		if len(during) < 5 || slices.Contains(during, false) || b.State.Folders["/a"].LastSuccess.IsZero() {
			t.Errorf("awake during the work: %v", during)
		}

		// Stopped while it waits for the next attempt.
		b.repo.errs["backup /a"] = failure(restic.Offline)
		at(4*time.Hour, true)
		cancel()
		if err := <-done; err != nil || awake {
			t.Errorf("after the end: awake %v, error %v", awake, err)
		}
	})
}

func TestAwakeOnlyForWorkAtOnce(t *testing.T) {
	b := newBench(t, every4h("/a"))
	var asked []bool
	b.KeepAwake = func(want bool) { asked = append(asked, want) }
	b.repo.errs["backup /a"] = failure(restic.Offline)
	for name, do := range map[string]func() error{
		"BackUp":   func() error { return b.BackUp(t.Context(), b.Cfg.Folders) },
		"CheckNow": func() error { return b.CheckNow(t.Context(), false) },
	} {
		asked = nil
		if err := do(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(asked, []bool{true, false}) {
			t.Errorf("%s: %v", name, asked)
		}
	}
}
