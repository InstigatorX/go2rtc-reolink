package rtsp

import (
	"time"

	"github.com/pion/rtp"
)

// rtpContinuity belongs to one outgoing RTSP track. A replacement camera
// session can choose a new RTP clock origin even when it reuses the SSRC.
type rtpContinuity struct {
	rate            uint32
	rebased         bool
	last            time.Time
	ssrc, timestamp uint32
	sequence        uint16
	timeOffset      uint32
	seqOffset       uint16
}

// Translate only at an explicit session boundary. Preserve the outage in
// media time, then use fixed offsets so fragments, reordering, packet loss
// and unsigned RTP wrap retain their original meaning.
func (c *rtpContinuity) translate(h *rtp.Header, first bool) {
	if c.last.IsZero() {
		return
	}
	if first {
		c.rebased = true
		gap := time.Since(c.last)
		ticks := uint64(gap/time.Second)*uint64(c.rate) + uint64(gap%time.Second)*uint64(c.rate)/uint64(time.Second)
		c.timeOffset = c.timestamp + uint32(max(ticks, 1)) - h.Timestamp
		c.seqOffset = c.sequence + 1 - h.SequenceNumber
	}
	if !c.rebased {
		return
	}
	h.Timestamp += c.timeOffset
	h.SequenceNumber += c.seqOffset
	h.SSRC = c.ssrc
}

func (c *rtpContinuity) sent(h *rtp.Header) {
	c.last = time.Now()
	c.timestamp = h.Timestamp
	c.sequence = h.SequenceNumber
	c.ssrc = h.SSRC
}
