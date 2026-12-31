package core

import "time"

// A receiver's clock follows the media within a session. Only the first
// packet after an explicit source change needs an arrival-time estimate.
// The receiver lock protects this state together with the consumer list.
type mediaTimeline struct {
	start   time.Time
	origin  uint32
	highest int64
	offset  uint32
	pending bool
}

func (t *mediaTimeline) translate(ts, rate uint32) uint32 {
	if t.start.IsZero() {
		t.start = time.Now()
		t.origin = ts
		return ts
	}
	if t.pending {
		// Use the original anchor across every reconnect. Adding the outage
		// to each last packet instead would accumulate arrival jitter.
		d := time.Since(t.start)
		ticks := int64(d/time.Second)*int64(rate) + int64(d%time.Second)*int64(rate)/int64(time.Second)
		t.highest = max(ticks, t.highest+1)
		t.offset = t.origin + uint32(t.highest) - ts
		t.pending = false
	}

	// A fixed offset preserves fragments and presentation reordering.
	// Extend the high-water mark across unsigned wrap so a delayed B-frame
	// cannot move the next session's starting point backwards.
	out := ts + t.offset
	if delta := int32(out - (t.origin + uint32(t.highest))); delta > 0 {
		t.highest += int64(delta)
	}
	return out
}
