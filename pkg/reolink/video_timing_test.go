package reolink

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestTimingSliceHeaders(t *testing.T) {
	// Prefixes from x264 and x265 with two B pictures between references.
	for _, tc := range []struct {
		codec   string
		headers [][]byte
	}{
		{"H264", [][]byte{{0x65, 0x88, 0x84}, {0x41, 0x9a, 0x23}, {0x41, 0x9e, 0x41}, {1, 0x9e, 0x62}}},
		{"H265", [][]byte{{0x28, 1, 0xaf}, {2, 1, 0xd0}, {2, 1, 0xe0}, {0, 1, 0xe0}}},
	} {
		var v videoTiming
		for i, n := range tc.headers {
			data := annexB(n)
			if tc.codec == "H265" && i == 0 {
				data = annexB([]byte{0x44, 1, 0xc1, 0x72}, n)
			}
			payload := encodeAnnexBToAVCC(tc.codec, data)
			if got := v.sliceKind(tc.codec, payload); got != "IPBB"[i] {
				t.Fatalf("%s %d got %q", tc.codec, i, got)
			}
			v.observe([]uint32{0, 120000, 40000, 80000}[i], tc.codec, payload)
		}
		if got := v.snapshot(); got != (videoTimingStats{Pictures: 4, BFrames: 2, Backsteps: 1, BBacksteps: 1, BackstepMaxUS: 80000, ReorderDepth: 2}) {
			t.Fatal(got)
		}
	}
}

func TestTimingDiscontinuityAndWrap(t *testing.T) {
	var v videoTiming
	// PPS 0, two extra slice header bits, then a P slice.
	p := encodeAnnexBToAVCC("H265", annexB([]byte{0x44, 1, 0xc4}, []byte{2, 1, 0xf4}))
	if got := v.sliceKind("H265", p); got != 'P' {
		t.Fatalf("extra bits: %q", got)
	}
	v.observe(^uint32(0)-9, "H265", p)
	v.observe(10, "H265", p)
	v.observe(10, "H265", p)
	v.observe(8, "H265", p)
	v.discontinuity()
	v.observe(0, "H265", encodeAnnexBToAVCC("H265", annexB([]byte{2, 1, 0xe0})))
	if got := v.snapshot(); got != (videoTimingStats{Pictures: 5, Unknown: 1, Wraps: 1, Duplicates: 1, Backsteps: 1, BackstepMaxUS: 2, ReorderDepth: 2}) {
		t.Fatal(got)
	}
}

func TestTimingIsPassive(t *testing.T) {
	var timing videoTiming
	plain := mediaPipeline{}
	requireNoError(t, plain.configureVideo(testH264Keyframe(0)))
	observed := plain
	observed.timing = &timing
	for i, ts := range []uint32{0, 120000, 40000, 80000, 240000, 320000} {
		p := testH264PFrame(ts)
		p.Data = annexB([]byte{0x41, 0x9a, 0x23})
		if i == 0 || i == 5 {
			p = testH264Keyframe(ts)
		}
		if i == 2 || i == 3 {
			p.Data = annexB([]byte{0x41, 0x9e, 0x41})
		}
		q := p
		q.Data = append([]byte(nil), p.Data...)
		a, err := plain.videoFrame(p)
		requireNoError(t, err)
		b, err := observed.videoFrame(q)
		requireNoError(t, err)
		if !reflect.DeepEqual(a, b) || plain.videoTS != observed.videoTS || plain.videoResync != observed.videoResync {
			t.Fatalf("changed output at %d", i)
		}
	}
	data, err := json.Marshal(profileDiagnostics{videoTimingStats: timing.snapshot()})
	requireNoError(t, err)
	var out map[string]any
	requireNoError(t, json.Unmarshal(data, &out))
	if out["video_timestamp_resyncs"] != float64(1) || out["video_b_frames"] != float64(2) || out["video_pictures"] != float64(6) {
		t.Fatal(string(data))
	}
}
