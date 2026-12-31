package rtsp

import "github.com/pion/rtp"

// The shared receiver owns timestamp continuity. Each outgoing RTSP track
// retains its SSRC and sequence space from the last successful network write.
type rtpContinuity struct {
	ssrc      uint32
	sequence  uint16
	seqOffset uint16
	rebased   bool
}

func (c *rtpContinuity) translate(h *rtp.Header, first bool) {
	if first && c.ssrc != 0 {
		c.seqOffset = c.sequence + 1 - h.SequenceNumber
		c.rebased = true
	}
	if c.rebased {
		h.SequenceNumber += c.seqOffset
		h.SSRC = c.ssrc
	}
}

func (c *rtpContinuity) sent(h *rtp.Header) {
	c.sequence = h.SequenceNumber
	c.ssrc = h.SSRC
}
