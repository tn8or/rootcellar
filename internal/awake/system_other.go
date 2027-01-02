// SPDX-License-Identifier: MPL-2.0

//go:build !darwin && !windows

package awake

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// onMains tells whether there is mains power, also if the system does not say.
func onMains() bool { return !onBatteryIn("/sys/class/power_supply") }

// onBatteryIn reads what Linux tells about power. A battery can be in a mouse too, which has
// the scope "Device". One that discharges counts only if nothing else gives power, as some do
// that under load while they are plugged in.
func onBatteryIn(folder string) bool {
	supplies, err := os.ReadDir(folder)
	if err != nil {
		return false
	}
	discharging := false
	for _, s := range supplies {
		is := func(name, want string) bool {
			b, err := os.ReadFile(filepath.Join(folder, s.Name(), name))
			return err == nil && strings.TrimSpace(string(b)) == want
		}
		switch {
		case is("scope", "Device"):
		case is("type", "Battery"):
			discharging = discharging || is("status", "Discharging")
		case is("online", "1"):
			return false
		}
	}
	return discharging
}

func hold() (release func(), err error) {
	return nil, errors.New("not supported on this system")
}
