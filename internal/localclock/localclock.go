// Package localclock is the oscillator being disciplined.
//
// Readings are wall time at start plus elapsed monotonic time, in seconds.
// The monotonic clock is never stepped, so it behaves like a free-running
// oscillator (on Linux the kernel may still slew it if NTP is running; for a
// clean demonstration run with NTP disabled).
package localclock

import "time"

type Clock struct{ start time.Time }

func New() *Clock { return &Clock{start: time.Now()} }

// Now returns the local reading in seconds.
func (c *Clock) Now() float64 {
	return float64(c.start.UnixNano())/1e9 + time.Since(c.start).Seconds()
}

// ToTime converts a reading to a time.Time for display.
func ToTime(s float64) time.Time {
	sec := int64(s)
	return time.Unix(sec, int64((s-float64(sec))*1e9)).UTC()
}
