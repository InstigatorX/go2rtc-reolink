package pcm

import (
	"bytes"
	"io"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestPCMUProducerSampleClock(t *testing.T) {
	p, err := Open(bytes.NewReader(make([]byte, 3*1024)))
	if err != nil {
		t.Fatal(err)
	}
	media := p.Medias[0]
	track, err := p.GetTrack(media, media.Codecs[0])
	if err != nil {
		t.Fatal(err)
	}
	var got []uint32
	track.Input = func(packet *core.Packet) {
		got = append(got, packet.Timestamp)
	}
	if err = p.Start(); err != io.EOF {
		t.Fatal(err)
	}
	if want := []uint32{0, 1024, 2048}; !slices.Equal(got, want) {
		t.Fatalf("timestamps %v, want %v", got, want)
	}
}
