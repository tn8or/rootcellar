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

func TestWaitsForPower(t *testing.T) {
	b := newBench(t, every4h("/a"), every4h("/b"))
	battery := true
	b.OnBattery = func() bool { return battery }
	b.wantCalls(0)
	if !b.saved().Unplugged {
		t.Error("the state does not tell that it waits")
	}

	// What a person asks for is done, and no more than that.
	b.BackUpSoon("/b")
	b.wantCalls(time.Minute, "backup /b")
	if s := b.saved().Folders["/b"]; s.ByPerson || s.Asked || s.LastSuccess.IsZero() {
		t.Errorf("after it was done: %+v", s)
	}
	b.wantCalls(2 * time.Minute)
	if err := b.BackUp(t.Context(), b.Cfg.Folders[:1]); err != nil || !slices.Contains(b.repo.calls, "backup /a") {
		t.Errorf("at once: %v, %q", err, b.repo.calls)
	}

	battery = false
	calls, _ := b.tick(5 * time.Hour)
	if len(calls) < 3 || calls[0] != "backup /b" && calls[0] != "backup /a" || b.saved().Unplugged {
		t.Errorf("with power: %q", calls)
	}
}

// A person who has asked does not have to ask again because the first attempt failed, or as the
// photos come in portions.
func TestAskedOnBatteryUntilItSucceeds(t *testing.T) {
	b := newBench(t, every4h("/a"))
	b.OnBattery = func() bool { return true }
	b.BackUpSoon("/a")
	b.repo.errs["backup /a"] = failure(restic.Offline)
	b.wantCalls(0, "backup /a")
	b.wantCalls(time.Minute) // the wait after a failure
	delete(b.repo.errs, "backup /a")
	b.repo.more = true
	b.wantCalls(10*time.Minute, "backup /a")
	b.repo.more = false
	b.wantCalls(11*time.Minute, "backup /a")
	b.wantCalls(10 * time.Hour)
}

// More that comes from a backup that nobody asked for waits.
func TestMoreWaitsForPower(t *testing.T) {
	b := newBench(t, every4h("/a")).maintained()
	battery := false
	b.OnBattery = func() bool { return battery }
	b.repo.more = true
	b.wantCalls(0, "backup /a")
	battery = true
	b.wantCalls(time.Minute)
	battery = false
	b.wantCalls(2*time.Minute, "backup /a")
}

// stopping is a repo whose backup lasts for an hour, or until it is stopped.
type stopping struct{ *fakeRepo }

func (r stopping) Backup(ctx context.Context, folder string, excludes []string) (restic.BackupResult, error) {
	select {
	case <-ctx.Done():
		r.calls = append(r.calls, "stopped "+folder)
		return restic.BackupResult{}, ctx.Err()
	case <-time.After(time.Hour):
	}
	return r.fakeRepo.Backup(ctx, folder, excludes)
}

func TestPowerGoesDuringBackup(t *testing.T) {
	for name, tc := range map[string]struct {
		asked bool
		gone  time.Duration // for how long there is no power
		want  []string
	}{
		"for a moment": {gone: 50 * time.Second, want: []string{"backup /a"}},
		"for long":     {gone: 30 * time.Minute, want: []string{"stopped /a", "backup /a"}},
		"asked for":    {asked: true, gone: 30 * time.Minute, want: []string{"backup /a"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBench(t, every4h("/a"))
				b.now = time.Now()
				b.maintained()
				b.Now, b.Repo = time.Now, stopping{b.repo}
				began := time.Now()
				b.OnBattery = func() bool {
					d := time.Since(began)
					return d > 10*time.Minute && d <= 10*time.Minute+tc.gone
				}
				if tc.asked {
					b.BackUpSoon("/a")
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error)
				go func() { done <- b.Run(ctx) }()

				time.Sleep(20 * time.Minute)
				synctest.Wait()
				s := b.saved()
				if stopped := len(tc.want) > 1; s.Folders["/a"].NoPower != stopped || stopped && (!s.NotIndexed || !s.Unplugged) {
					t.Errorf("without power: %+v", s)
				}
				if f := s.Folders["/a"].Failures; f.Count+f.Offline > 0 || len(b.events) > 0 {
					t.Errorf("it counts as a failure: %+v, %+v", f, b.events)
				}
				time.Sleep(100 * time.Minute)
				cancel()
				if err := <-done; err != nil {
					t.Error(err)
				}
				if !slices.Equal(b.repo.calls, tc.want) {
					t.Errorf("%q, want %q", b.repo.calls, tc.want)
				}
				if f := b.State.Folders["/a"]; f.NoPower || f.LastSuccess.IsZero() || b.repo.reindexed != len(tc.want)-1 {
					t.Errorf("at the end, after %d times of indexing: %+v", b.repo.reindexed, f)
				}
			})
		})
	}
}

func TestForgetFolderKeepsWhoAsked(t *testing.T) {
	b := newBench(t, every4h("/a")).succeeded("/a")
	b.BackUpSoon("/a")
	b.ForgetFolder("/a")
	if s := b.State.Folders["/a"]; !s.ByPerson || !s.Asked {
		t.Errorf("%+v", s)
	}
}
