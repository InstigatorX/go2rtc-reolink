package core

import (
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

func TestSender(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		recv := make(chan *Packet, 3)
		sender := NewSender(nil, &Codec{})
		defer sender.Close()
		sender.Output = func(packet *Packet) { recv <- packet }

		if got := sender.State(); got != "new" {
			t.Fatalf("state = %q, want new", got)
		}
		sender.Start()
		if got := sender.State(); got != "connected" {
			t.Fatalf("state = %q, want connected", got)
		}

		packets := []*Packet{{Payload: []byte{1}}, {Payload: []byte{2}}}
		for _, packet := range packets {
			sender.Input(packet)
		}
		if sender.Packets != 2 || sender.Drops != 0 {
			t.Fatalf("packets = %d, drops = %d; want 2, 0", sender.Packets, sender.Drops)
		}

		sender.Close()
		if got := sender.State(); got != "closed" {
			t.Fatalf("state = %q, want closed", got)
		}
		sender.Input(&Packet{})
		if sender.Packets != 2 || sender.Drops != 1 {
			t.Fatalf("packets = %d, drops = %d; want 2, 1", sender.Packets, sender.Drops)
		}

		synctest.Wait()
		select {
		case <-sender.done:
		default:
			t.Fatal("sender did not finish")
		}
		if got := len(recv); got != len(packets) {
			t.Fatalf("received %d packets, want %d", got, len(packets))
		}
		for i, want := range packets {
			if got := <-recv; got != want {
				t.Fatalf("packet %d = %p, want %p", i, got, want)
			}
		}
	})
}

func TestReceiverReplace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		codec := &Codec{Name: CodecH264}
		first := NewReceiver(nil, codec)
		second := NewReceiver(nil, codec)
		sender := NewSender(nil, codec)
		defer sender.Close()
		recv := make(chan *Packet, 3)
		sender.Output = func(packet *Packet) { recv <- packet }
		sender.WithParent(first)
		sender.Start()

		p1 := &Packet{Payload: []byte{1}}
		first.Input(p1)
		synctest.Wait()
		select {
		case got := <-recv:
			if got != p1 {
				t.Fatalf("first packet = %p, want %p", got, p1)
			}
		default:
			t.Fatal("first packet not received")
		}

		first.Replace(second)
		first.Close()
		first.Input(&Packet{Payload: []byte{3}})
		p2 := &Packet{Payload: []byte{2}}
		second.Input(p2)
		synctest.Wait()
		select {
		case got := <-recv:
			if got != p2 {
				t.Fatalf("second packet = %p, want %p", got, p2)
			}
		default:
			t.Fatal("replacement receiver did not deliver a packet")
		}

		sender.Close()
		synctest.Wait()
		select {
		case <-sender.done:
		default:
			t.Fatal("sender did not finish")
		}
		if len(recv) != 0 {
			t.Fatal("unexpected packet after receiver replacement")
		}
	})
}

func TestReceiverConcurrentGraphAccess(t *testing.T) {
	r := NewReceiver(nil, &Codec{})
	// Keep one sender attached while adding and removing another.
	a := NewSender(nil, r.Codec)
	b := NewSender(nil, r.Codec)
	a.Bind(r)
	defer a.Close()
	defer b.Close()

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for range 1000 {
			r.Input(&Packet{Payload: []byte{1}})
		}
	}()
	go func() {
		defer wg.Done()
		for range 1000 {
			b.Bind(r)
			b.Node.Close()
		}
	}()
	go func() {
		defer wg.Done()
		for range 1000 {
			_ = r.Senders()
			_, _ = json.Marshal(r)
			_, _ = json.Marshal(a)
			_, _ = json.Marshal(b)
		}
	}()
	wg.Wait()

	if r.Packets != 1000 || r.Bytes != 1000 {
		t.Fatalf("receiver statistics: %d packets, %d bytes", r.Packets, r.Bytes)
	}
	if !slices.Equal(r.children(), []*Node{&a.Node}) {
		t.Fatal("wrong children after concurrent access")
	}
}

func TestSenderConcurrentState(t *testing.T) {
	s := NewSender(nil, &Codec{})
	s.Handler = func(*Packet) {}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 1000 {
			_ = s.State()
		}
		s.Wait()
	}()
	go func() {
		defer wg.Done()
		s.Start()
		s.Close()
	}()
	wg.Wait()
	s.Wait()
	if s.State() != "closed" {
		t.Fatal("sender is not closed")
	}
}

func TestSenderSourceChangeWithFullQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		track := NewReceiver(nil, &Codec{})
		s := NewSender(nil, track.Codec)
		defer s.Close()
		var got []byte
		s.OnSourceChange = func() { got = append(got, 0) }
		s.Handler = func(p *Packet) { got = append(got, p.Payload[0]) }
		s.Bind(track)
		for range cap(s.buf) {
			track.Input(&Packet{Payload: []byte{1}})
		}
		track.SourceChanged()
		track.Input(&Packet{Payload: []byte{2}}) // queue still full
		s.Start()
		synctest.Wait()
		track.Input(&Packet{Payload: []byte{3}})
		synctest.Wait()
		if s.Drops != 1 || len(got) != cap(s.buf)+2 || !slices.Equal(got[cap(s.buf)-1:], []byte{1, 0, 3}) {
			t.Fatalf("drops=%d, output=%v", s.Drops, got)
		}
	})
}

func TestSenderIgnoresStaleSource(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := NewReceiver(nil, &Codec{})
		next := NewReceiver(nil, old.Codec)
		// Switch sources while the old receiver is walking a snapshot.
		first := &Node{Input: func(p *Packet) {
			if p.Payload[0] == 2 {
				old.Replace(next)
			}
		}}
		first.WithParent(&old.Node)
		s := NewSender(nil, old.Codec)
		defer s.Close()
		var got []byte
		s.OnSourceChange = func() { got = append(got, 0) }
		s.Handler = func(p *Packet) { got = append(got, p.Payload[0]) }
		s.HandleRTP(old)
		// A consumer without a source-change callback also rejects stale
		// packets, but never receives a queue marker.
		plain := NewSender(nil, old.Codec)
		defer plain.Close()
		var media []byte
		plain.Handler = func(p *Packet) { media = append(media, p.Payload[0]) }
		plain.HandleRTP(old)
		old.Input(&Packet{Payload: []byte{1}})
		old.Input(&Packet{Payload: []byte{2}})
		next.Input(&Packet{Payload: []byte{3}})
		synctest.Wait()
		if !slices.Equal(media, []byte{1, 3}) {
			t.Fatalf("plain output %v, want [1 3]", media)
		}
		if !slices.Equal(got, []byte{1, 0, 3}) {
			t.Fatalf("output %v, want [1 0 3]", got)
		}
	})
}
