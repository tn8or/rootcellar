// SPDX-License-Identifier: MPL-2.0

package awake

import (
	"errors"
	"testing"
	"time"
)

type fakeSystem struct {
	mains      bool
	err        error
	held, made int
}

func (f *fakeSystem) keeper(now *time.Time) *Keeper {
	return &Keeper{
		now:     func() time.Time { return *now },
		onMains: func() bool { return f.mains },
		hold: func() (func(), error) {
			if f.err != nil {
				return nil, f.err
			}
			f.held++
			f.made++
			return func() { f.held-- }, nil
		},
	}
}

func TestKeeper(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	f := &fakeSystem{mains: true}
	k := f.keeper(&now)
	want := func(when string, wanted bool, held, made int) {
		t.Helper()
		k.Set(wanted)
		if f.held != held || f.made != made {
			t.Errorf("%s: %d held and %d made, want %d and %d", when, f.held, f.made, held, made)
		}
		now = now.Add(time.Minute)
	}
	want("before anything", false, 0, 0)
	want("work", true, 1, 1)
	want("still work", true, 1, 1)
	f.mains = false
	want("unplugged", true, 0, 1)
	f.mains = true
	want("plugged in", true, 1, 2)
	want("done", false, 0, 2)
	want("work again", true, 1, 3)
	// Windows forgets it when a person puts the computer to sleep.
	now = now.Add(time.Hour)
	want("after sleep", true, 1, 4)
	want("done again", false, 0, 4)
}

func TestKeeperTellsOnceThatItFails(t *testing.T) {
	now := time.Now()
	f := &fakeSystem{mains: true, err: errors.New("no")}
	k := f.keeper(&now)
	told := 0
	k.Failed = func(error) { told++ }
	for range 3 {
		k.Set(true)
	}
	k.Set(false)
	if told != 1 {
		t.Errorf("told %d times", told)
	}
}
