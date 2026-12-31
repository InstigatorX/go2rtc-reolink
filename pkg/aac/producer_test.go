package aac

import (
	"bytes"
	"io"
	"slices"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
)

func TestADTSProducerSampleClock(t *testing.T) {
	for _, rate := range []uint32{8000, 16000, 44100, 48000} {
		codec := ConfigToCodec(EncodeConfig(TypeAACLC, rate, 1, false))
		var stream []byte
		for _, blocks := range []byte{1, 2, 4, 1} {
			frame := append(CodecToADTS(codec), bytes.Repeat([]byte{0xe0}, int(blocks))...)
			frame[6] |= blocks - 1
			WriteADTSSize(frame, uint16(len(frame)))
			stream = append(stream, frame...)
		}
		if got := ADTSTimeSize(stream); got != 8192 {
			t.Fatalf("%d Hz: total sample count %d", rate, got)
		}
		p, err := Open(bytes.NewReader(stream))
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
		if want := []uint32{0, 1024, 3072, 7168}; !slices.Equal(got, want) {
			t.Fatalf("%d Hz: timestamps %v, want %v", rate, got, want)
		}
	}
}
