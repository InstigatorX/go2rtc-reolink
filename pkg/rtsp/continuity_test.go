package rtsp

import (
	"encoding/binary"
	"net/url"
	"testing"
	"testing/synctest"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/aac"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

// Keep a single RTSP client connected while the stream replaces its receiver,
// just as internal/streams.Producer.reconnect does after a camera read error.
func TestRTSPReceiverReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &interleavedBufferConn{}
		c := &Conn{conn: conn, mode: core.ModePassiveConsumer}
		c.state.Store(StatePlay)
		c.playOK.Store(true)
		codec := &core.Codec{Name: core.CodecH265, ClockRate: 90000, PayloadType: 96}
		media := &core.Media{Kind: core.KindVideo, Direction: core.DirectionRecvonly}
		newTrack := func() *core.Receiver { return core.NewReceiver(media, codec) }
		track := newTrack()
		if err := c.AddTrack(media, codec, track); err != nil {
			t.Fatal(err)
		}
		defer c.Senders[0].Close()
		send := func(seq uint16, ts, ssrc uint32, marker bool) {
			pkt := &rtp.Packet{Header: rtp.Header{SequenceNumber: seq, Timestamp: ts, SSRC: ssrc, Marker: marker}, Payload: []byte{1}}
			track.Input(pkt)
			synctest.Wait()
			if pkt.SequenceNumber != seq || pkt.Timestamp != ts || pkt.SSRC != ssrc {
				t.Fatal("source packet was modified")
			}
		}
		check := func(seq uint16, ts uint32) {
			t.Helper()
			b := conn.buf.Next(4)
			if len(b) != 4 || b[0] != '$' {
				t.Fatalf("missing RTP packet %d", seq)
			}
			var pkt rtp.Packet
			if err := pkt.Unmarshal(conn.buf.Next(int(binary.BigEndian.Uint16(b[2:])))); err != nil {
				t.Fatal(err)
			}
			if pkt.SequenceNumber != seq || pkt.Timestamp != ts || pkt.SSRC != 42 {
				t.Fatalf("got sequence %d time %d SSRC %d, want %d %d 42", pkt.SequenceNumber, pkt.Timestamp, pkt.SSRC, seq, ts)
			}
		}
		replace := func() {
			next := newTrack()
			track.Replace(next)
			track = next
		}
		send(65535, 900000, 42, true)
		check(65535, 900000)
		send(0, 906000, 42, false) // truncated access unit
		time.Sleep(time.Second)
		replace()
		send(300, 0, 42, false) // camera reused its SSRC but reset its clock
		send(301, 0, 42, true)
		check(0, 990000)
		check(1, 990000)
		send(303, 12000, 42, true)
		send(304, 6000, 42, true)
		check(3, 1002000) // preserve packet loss
		check(4, 996000)  // preserve B-frame reordering
		time.Sleep(2 * time.Second)
		replace()
		replace() // no packets in the intermediate generation
		send(65535, 0xfffffff0, 77, true)
		send(0, 5984, 77, true)
		// Exactly three seconds since the first packet. The burst of
		// reordered frames above must not add a frame to the gap.
		check(5, 1170000)
		check(6, 1176000)
		if conn.buf.Len() != 0 {
			t.Fatal("unexpected trailing packets")
		}
	})
}

func TestRTSPAudioSessionChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &interleavedBufferConn{}
		c := &Conn{conn: conn, mode: core.ModePassiveConsumer}
		c.state.Store(StatePlay)
		c.playOK.Store(true)
		codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
		track := core.NewReceiver(nil, codec)
		if err := c.AddTrack(nil, codec, track); err != nil {
			t.Fatal(err)
		}
		defer c.Senders[0].Close()
		send := func(ssrc, ts uint32, seq uint16) rtp.Header {
			p := &rtp.Packet{Header: rtp.Header{SSRC: ssrc, Timestamp: ts, SequenceNumber: seq}, Payload: []byte{1}}
			track.Input(p)
			synctest.Wait()
			var got rtp.Packet
			if conn.buf.Len() != 17 {
				t.Fatalf("expected one audio packet, got %d bytes", conn.buf.Len())
			}
			if err := got.Unmarshal(conn.buf.Next(17)[4:]); err != nil {
				t.Fatal(err)
			}
			if p.Marker || got.Marker {
				t.Fatal("audio marker modified")
			}
			return got.Header
		}
		send(5, 0xffffff50, 10)
		time.Sleep(20 * time.Millisecond)
		if h := send(6, 0xfffffff0, 11); h.SSRC != 6 || h.Timestamp != 0xfffffff0 {
			t.Fatalf("changed original session: %+v", h)
		}
		time.Sleep(250 * time.Millisecond)
		track.SourceChanged()
		if h := send(8, 1000000, 1); h.SSRC != 6 || h.Timestamp != 1984 || h.SequenceNumber != 12 {
			t.Fatalf("wrong audio clock after session change: %+v", h)
		}
	})
}

func TestRTSPReconnectDuringLargeFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := &interleavedBufferConn{}
		c := &Conn{conn: conn, mode: core.ModePassiveConsumer}
		c.state.Store(StatePlay)
		c.playOK.Store(true)
		codec := &core.Codec{Name: core.CodecH264, ClockRate: 90000, PayloadType: 96}
		track := core.NewReceiver(nil, codec)
		if err := c.AddTrack(nil, codec, track); err != nil {
			t.Fatal(err)
		}
		defer c.Senders[0].Close()
		const packetSize = 65536
		payload := make([]byte, packetSize-intHdr-rtpHdr)
		count := maxBuf / packetSize
		for i := 0; i <= count; i++ {
			track.Input(&rtp.Packet{Header: rtp.Header{Timestamp: 100, SequenceNumber: uint16(i)}, Payload: payload})
		}
		synctest.Wait()
		if conn.buf.Len() != count*packetSize {
			t.Fatalf("expected partial frame, got %d bytes", conn.buf.Len())
		}
		conn.buf.Reset()
		track.SourceChanged()
		time.Sleep(time.Second)
		track.Input(&rtp.Packet{Header: rtp.Header{Marker: true, SequenceNumber: 700}, Payload: []byte{1}})
		synctest.Wait()
		if conn.buf.Len() != 17 {
			t.Fatalf("expected only replacement packet, got %d bytes", conn.buf.Len())
		}
		var got rtp.Packet
		if err := got.Unmarshal(conn.buf.Bytes()[4:]); err != nil {
			t.Fatal(err)
		}
		if got.SequenceNumber != uint16(count) || got.Timestamp != 90100 {
			t.Fatalf("incorrect continuation after partial frame: %+v", got.Header)
		}
	})
}

func TestRawAACReconnect(t *testing.T) {
	for _, tc := range []struct {
		name, query, config string
		rate, frame         uint32
	}{
		{"default", "", "1588", 8000, 1024},
		{"source", "aac_clock=source", "1588", 8000, 1024},
		{"short ELD", "aac_clock=source", "f8ec3000", 24000, 480},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn := &interleavedBufferConn{}
				c := &Conn{conn: conn, mode: core.ModePassiveConsumer, URL: &url.URL{RawQuery: tc.query}}
				c.state.Store(StatePlay)
				c.playOK.Store(true)
				codec := &core.Codec{Name: core.CodecAAC, ClockRate: tc.rate, PayloadType: core.PayloadTypeRAW, FmtpLine: aac.FMTP + tc.config}
				r := core.NewReceiver(nil, codec)
				if err := c.AddTrack(nil, codec, r); err != nil {
					t.Fatal(err)
				}
				defer c.Senders[0].Close()
				send := func(ts uint32) uint32 {
					t.Helper()
					r.Input(&rtp.Packet{Header: rtp.Header{Timestamp: ts}, Payload: []byte{1}})
					synctest.Wait()
					b := conn.buf.Next(conn.buf.Len())
					if len(b) < 4 {
						t.Fatal("missing audio packet")
					}
					var pkt rtp.Packet
					if err := pkt.Unmarshal(b[4:]); err != nil {
						t.Fatal(err)
					}
					return pkt.Timestamp
				}
				base := send(0xfffffff0)
				time.Sleep(2 * time.Second)
				next := core.NewReceiver(nil, codec)
				r.Replace(next)
				r = next
				got := send(500)
				if got-base != 2*tc.rate {
					t.Fatalf("gap %d ticks, want %d", got-base, 2*tc.rate)
				}
				if step := send(0) - got; step != tc.frame {
					t.Fatalf("step after clock rollback %d, want %d", step, tc.frame)
				}
			})
		})
	}
}
