// SPDX-License-Identifier: MPL-2.0

package progress

import (
	"path/filepath"
	"testing"
	"time"
)

func TestTraffic(t *testing.T) {
	path := filepath.Join(t.TempDir(), "traffic.json")
	started := time.Now()
	w := &TrafficWriter{Path: path}
	if _, ok := ReadTraffic(path, started, started); ok {
		t.Error("traffic without a file")
	}
	at := func(seconds int) time.Time { return started.Add(time.Duration(seconds) * time.Second) }
	read := func(seconds int) Traffic {
		t.Helper()
		got, ok := ReadTraffic(path, started, at(seconds))
		if !ok {
			t.Fatal("no traffic")
		}
		return got
	}
	w.Update(at(0), 1000, 1)
	if got := read(1); got.SpeedKnown || got.Connections != 1 {
		t.Errorf("at first %+v", got)
	}
	for s := 5; s <= 100; s += 5 {
		w.Update(at(s), 1000+int64(s)*100, 4)
	}
	if got := read(101); !got.SpeedKnown || got.Speed != 100 || got.Connections != 4 || got.Bytes != 11000 {
		t.Errorf("steady %+v", got)
	}
	for s := 105; s <= 170; s += 5 {
		w.Update(at(s), 11000, 4)
	}
	if got := read(171); !got.SpeedKnown || got.Speed != 0 {
		t.Errorf("quiet %+v", got)
	}
	w.Update(at(4000), 11000, 4) // after sleep
	if got := read(4001); got.SpeedKnown {
		t.Errorf("after sleep %+v", got)
	}
	if _, ok := ReadTraffic(path, started, at(4060)); ok {
		t.Error("old traffic counts")
	}
	if _, ok := ReadTraffic(path, at(4001), at(4002)); ok {
		t.Error("traffic from before the backup counts")
	}
}
