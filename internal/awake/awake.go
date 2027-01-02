// SPDX-License-Identifier: MPL-2.0

// Package awake keeps the computer from going to sleep by itself while there is work to
// do. The person can still put it to sleep, as by closing the lid.
package awake

import "time"

// longestGap is the longest time between two calls of Set that does not mean that the
// computer has slept in between.
const longestGap = 2 * time.Minute

// reason is what "powercfg /requests" shows on Windows.
const reason = "Rootcellar is backing up"

// Keeper keeps the computer awake while it is wanted and there is mains power. On a
// battery, the work must not use it up. A Keeper is not for use by several goroutines.
type Keeper struct {
	Failed func(error) // may be nil; is called once if the system refuses

	now     func() time.Time
	onMains func() bool
	hold    func() (release func(), err error)

	release func() // nil if nothing is held
	last    time.Time
	failed  bool
}

// New returns a Keeper for this system.
func New() *Keeper { return &Keeper{now: time.Now, onMains: onMains, hold: hold} }

// OnBattery tells whether the computer runs on its battery now. It does not if the system does
// not say, or if there is no battery.
func OnBattery() bool { return !onMains() }

// Set says whether the computer should stay awake from now on. It must be called every
// minute while it should, as that is when it notices that the power cable was pulled out
// or put in.
func (k *Keeper) Set(want bool) {
	now := k.now().Round(0) // the wall clock, as the other may stand still in sleep
	slept := now.Sub(k.last) > longestGap
	k.last = now
	want = want && k.onMains()
	// Windows drops the request when a person puts the computer to sleep.
	if k.release != nil && (!want || slept) {
		k.release()
		k.release = nil
	}
	if !want || k.release != nil {
		return
	}
	release, err := k.hold()
	if err == nil {
		k.release = release
	} else if !k.failed && k.Failed != nil {
		k.failed = true
		k.Failed(err)
	}
}
