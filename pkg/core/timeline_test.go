package core

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestReceiverMediaClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		codec := &Codec{Name: CodecH265, ClockRate: 90000}
		r := NewReceiver(nil, codec)
		var got []uint32
		r.AppendChild(&Node{Input: func(p *Packet) { got = append(got, p.Timestamp) }})
		write := func(ts uint32) {
			p := &Packet{}
			p.Timestamp = ts
			r.Input(p)
			if p.Timestamp != ts {
				t.Fatal("producer packet changed")
			}
		}
		replace := func() {
			next := NewReceiver(nil, codec)
			r.Replace(next)
			r = next
		}
		const base = 0xfffffff0
		write(base)
		time.Sleep(time.Second)
		write(89984) // wrap during the original session
		time.Sleep(time.Second)
		replace()
		write(3000000000)
		write(3000000000) // two fragments
		write(3000012000)
		write(3000006000) // reordered presentation time
		time.Sleep(time.Second)
		replace()
		replace() // a failed attempt with no media
		write(0)
		time.Sleep(time.Second)
		r.SourceChanged()
		write(123456)
		want := []uint32{base, 89984, 179984, 179984, 191984, 185984, 269984, 359984}
		if !slices.Equal(got, want) {
			t.Fatalf("timestamps %v, want %v", got, want)
		}
	})
}

func TestReceiverReconnectAheadOfLocalTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewReceiver(nil, &Codec{Name: CodecH264, ClockRate: 90000})
		var got uint32
		r.AppendChild(&Node{Input: func(p *Packet) { got = p.Timestamp }})
		for _, ts := range []uint32{0, 90000, 84000} {
			p := &Packet{}
			p.Timestamp = ts
			r.Input(p)
		}
		r.SourceChanged()
		r.Input(&Packet{})
		if got <= 90000 {
			t.Fatalf("reconnect rewound past buffered frames: %d", got)
		}
	})
}

func TestContinuousProducerOwnsClock(t *testing.T) {
	codec := &Codec{Name: CodecPCMA, ClockRate: 8000}
	old, next := NewReceiver(nil, codec), NewReceiver(nil, codec)
	old.ContinuousClock, next.ContinuousClock = true, true
	var got []uint32
	old.AppendChild(&Node{Input: func(p *Packet) { got = append(got, p.Timestamp) }})
	for i, r := range []*Receiver{old, next} {
		if i == 1 {
			old.Replace(next)
		}
		p := &Packet{}
		p.Timestamp = uint32(8000 + i*12345)
		r.Input(p)
	}
	if !slices.Equal(got, []uint32{8000, 20345}) {
		t.Fatalf("producer timing overridden: %v", got)
	}
}
