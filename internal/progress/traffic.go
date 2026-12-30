// SPDX-License-Identifier: MPL-2.0

package progress

import (
	"encoding/json"
	"os"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// Traffic is what has gone over the network to a server and back at the time At.
type Traffic struct {
	At          time.Time
	Connections int
	Bytes       int64 // both ways, since restic started

	// Speed is in bytes a second, over the last minute. It is only known if SpeedKnown
	// is set.
	Speed      int64
	SpeedKnown bool
}

// TrafficWriter writes the traffic to the file at Path.
type TrafficWriter struct {
	Path string

	samples []sample // oldest first
}

// Update takes how many bytes have gone both ways in all at the time now, and over how many
// connections. What cannot be written is lost.
func (w *TrafficWriter) Update(now time.Time, bytes int64, connections int) {
	now = now.Round(0)
	if n := len(w.samples); n > 0 && (now.Before(w.samples[n-1].at) || now.Sub(w.samples[n-1].at) > longestGap) {
		w.samples = nil // the clock was changed, or the computer was asleep
	}
	w.samples = append(w.samples, sample{at: now, bytes: bytes})
	for len(w.samples) > 1 && now.Sub(w.samples[1].at) >= speedOver {
		w.samples = w.samples[1:]
	}
	t := Traffic{At: now, Connections: connections, Bytes: bytes}
	if over := now.Sub(w.samples[0].at); over >= leastSpeedOver {
		t.Speed = int64(float64(bytes-w.samples[0].bytes) / over.Seconds())
		t.SpeedKnown = true
	}
	if b, err := json.Marshal(t); err == nil {
		atomicfile.Write(w.Path, b, nil)
	}
}

// ReadTraffic returns what is in the file at path, or false if it tells nothing about a
// backup that began at started and runs now.
func ReadTraffic(path string, started, now time.Time) (Traffic, bool) {
	var t Traffic
	b, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(b, &t) != nil {
		return Traffic{}, false
	}
	age := now.Sub(t.At)
	return t, !t.At.Before(started) && age >= 0 && age < longestGap
}
