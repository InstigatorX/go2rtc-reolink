package reolink

import (
	"encoding/binary"
	"sync"

	"github.com/AlexxIT/go2rtc/pkg/bits"
)

type videoTimingStats struct {
	Pictures         uint64 `json:"video_pictures"`
	BFrames          uint64 `json:"video_b_frames"`
	Unknown          uint64 `json:"video_slice_unknown"`
	Backsteps        uint64 `json:"video_timestamp_backsteps"`
	BackstepMaxUS    uint32 `json:"video_timestamp_backstep_max_us"`
	BBacksteps       uint64 `json:"video_timestamp_b_backsteps"`
	UnknownBacksteps uint64 `json:"video_timestamp_unknown_backsteps"`
	Duplicates       uint64 `json:"video_timestamp_duplicates"`
	Wraps            uint64 `json:"video_timestamp_wraps"`
	Resyncs          uint64 `json:"video_timestamp_resyncs"`
	ReorderDepth     int    `json:"video_reorder_depth"`
}

// Only the producer worker touches the parser and timestamp history.
// API readers take a copy of the counters, never the media payload.
type videoTiming struct {
	mu      sync.Mutex
	stats   videoTimingStats
	hevcPPS [64]struct {
		valid bool
		extra byte
	}
	recent [16]uint32
	count  int
}

func (v *videoTiming) snapshot() videoTimingStats {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.stats
}

func (v *videoTiming) timestampResync() {
	v.mu.Lock()
	v.stats.Resyncs++
	v.mu.Unlock()
}

func (v *videoTiming) discontinuity() {
	v.count = 0
	clear(v.hevcPPS[:])
}

func (v *videoTiming) observe(ts uint32, codec string, payload []byte) {
	kind := v.sliceKind(codec, payload)
	v.mu.Lock()
	defer v.mu.Unlock()
	s := &v.stats
	s.Pictures++
	switch kind {
	case 'B':
		s.BFrames++
	case 0:
		s.Unknown++
	}
	if v.count > 0 {
		prev := v.recent[0]
		delta := int32(ts - prev)
		switch {
		case delta < 0:
			s.Backsteps++
			s.BackstepMaxUS = max(s.BackstepMaxUS, prev-ts)
			switch kind {
			case 'B':
				s.BBacksteps++
			case 0:
				s.UnknownBacksteps++
			}
		case delta == 0:
			s.Duplicates++
		case ts < prev:
			s.Wraps++
		}
		// Largest arrival distance to an earlier picture with a later timestamp.
		// This is timestamp evidence, not a decoded picture order count.
		for i, t := range v.recent[:v.count] {
			if int32(ts-t) < 0 {
				s.ReorderDepth = max(s.ReorderDepth, i+1)
			}
		}
	}
	copy(v.recent[1:], v.recent[:])
	v.recent[0] = ts
	v.count = min(v.count+1, len(v.recent))
}

// Only inspect a bounded RBSP prefix. Never rewrite the producer's NALs.
func slicePrefix(src []byte, dst *[24]byte) []byte {
	n, zeros := 0, 0
	for _, b := range src {
		if zeros == 2 && b == 3 {
			zeros = 0
			continue
		}
		dst[n] = b
		n++
		if n == len(dst) {
			break
		}
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return dst[:n]
}

// Input has passed inspectVideoPayload. Count one first slice per picture.
// Unknown is distinct from non-B, especially when an HEVC PPS is missing.
func (v *videoTiming) sliceKind(codec string, payload []byte) byte {
	var prefix [24]byte
	for len(payload) >= 4 {
		size := binary.BigEndian.Uint32(payload)
		payload = payload[4:]
		if size < 2 || uint64(size) > uint64(len(payload)) {
			return 0
		}
		n := payload[:size]
		payload = payload[size:]
		if codec == "H264" {
			typ := n[0] & 31
			if typ != 1 && typ != 5 {
				continue
			}
			r := bits.NewReader(slicePrefix(n[1:], &prefix))
			if r.ReadUEGolomb() != 0 {
				continue
			}
			st := r.ReadUEGolomb()
			pps := r.ReadUEGolomb()
			if r.EOF || st > 9 || pps > 255 || (typ == 5 && st%5 != 2 && st%5 != 4) {
				return 0
			}
			return "PBISI"[st%5]
		}
		if codec != "H265" || n[0]&1 != 0 || n[1]&0xf8 != 0 {
			continue
		}
		typ := (n[0] >> 1) & 63
		if typ == 34 {
			r := bits.NewReader(slicePrefix(n[2:], &prefix))
			id := r.ReadUEGolomb()
			if r.EOF || id >= 64 {
				continue
			}
			sps := r.ReadUEGolomb()
			r.ReadBits(2) // dependent_slice_segments_enabled_flag, output_flag_present_flag
			extra := r.ReadBits8(3)
			v.hevcPPS[id].valid = !r.EOF && sps < 16
			v.hevcPPS[id].extra = extra
			continue
		}
		if typ > 21 || (typ > 9 && typ < 16) {
			continue
		}
		r := bits.NewReader(slicePrefix(n[2:], &prefix))
		if r.ReadBit() == 0 {
			continue
		}
		if typ >= 16 {
			r.ReadBit()
		} // no_output_of_prior_pics_flag
		id := r.ReadUEGolomb()
		if r.EOF || id >= 64 || !v.hevcPPS[id].valid {
			return 0
		}
		r.ReadBits(v.hevcPPS[id].extra)
		st := r.ReadUEGolomb()
		if r.EOF || st > 2 || (typ >= 16 && st != 2) {
			return 0
		}
		return "BPI"[st]
	}
	return 0
}
