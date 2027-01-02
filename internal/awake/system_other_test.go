// SPDX-License-Identifier: MPL-2.0

//go:build !darwin && !windows

package awake

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOnBatteryIn(t *testing.T) {
	type files map[string]string
	charger := func(online string) files { return files{"type": "Mains", "online": online} }
	battery := func(status string) files { return files{"type": "Battery", "status": status} }
	mouse := files{"type": "Battery", "status": "Discharging", "scope": "Device"}
	for name, tc := range map[string]struct {
		supplies map[string]files
		want     bool
	}{
		"nothing known":     {nil, false},
		"only a mouse":      {map[string]files{"hidpp": mouse}, false},
		"unplugged":         {map[string]files{"AC": charger("0"), "BAT0": battery("Discharging"), "hidpp": mouse}, true},
		"plugged in":        {map[string]files{"AC": charger("1"), "BAT0": battery("Charging")}, false},
		"under load":        {map[string]files{"BAT0": battery("Discharging"), "ucsi": {"type": "USB", "online": "1"}}, false},
		"full":              {map[string]files{"AC": charger("1"), "BAT0": battery("Not charging")}, false},
		"two, one is empty": {map[string]files{"BAT0": battery("Unknown"), "BAT1": battery("Discharging")}, true},
	} {
		folder := t.TempDir()
		for supply, files := range tc.supplies {
			for file, text := range files {
				os.MkdirAll(filepath.Join(folder, supply), 0o700)
				if err := os.WriteFile(filepath.Join(folder, supply, file), []byte(text+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if got := onBatteryIn(folder); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if onBatteryIn(filepath.Join(t.TempDir(), "none")) {
		t.Error("on battery where the system tells nothing")
	}
}
