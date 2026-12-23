package audioformat

import (
	"math"
	"testing"
)

func TestOutputChannels(t *testing.T) {
	for in, want := range map[int]int{1: 1, 2: 2, 6: 2} {
		if got := OutputChannels(in); got != want {
			t.Errorf("OutputChannels(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestConverterInt16Mono48kPassthrough(t *testing.T) {
	c := NewConverter(Format{SampleRate: 48000, Channels: 1, BytesPerSample: 2})
	in := []int16{1000, -1000, 32767}
	pcm := make([]byte, 0, len(in)*2)
	for _, s := range in {
		pcm = append(pcm, byte(s), byte(s>>8))
	}
	got := c.Write(pcm)
	if len(got) != len(in) {
		t.Fatalf("len = %d, want %d", len(got), len(in))
	}
	for i := range in {
		if got[i] != in[i] {
			t.Errorf("sample %d = %d, want %d", i, got[i], in[i])
		}
	}
}

func TestConverterFloat32Stereo44100Resampled(t *testing.T) {
	c := NewConverter(Format{SampleRate: 44100, Channels: 2, BytesPerSample: 4, Float: true})
	const frames = 1000
	pcm := make([]byte, 0, frames*2*4)
	for i := 0; i < frames; i++ {
		v := float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/44100))
		for ch := 0; ch < 2; ch++ {
			bits := math.Float32bits(v)
			pcm = append(pcm, byte(bits), byte(bits>>8), byte(bits>>16), byte(bits>>24))
		}
	}
	got := c.Write(pcm)
	want := 2 * (frames * 48000 / 44100)
	if d := len(got) - want; d < -2 || d > 2 {
		t.Fatalf("len = %d, want %d ±2", len(got), want)
	}
}

func TestConverterDownmixSixChannels(t *testing.T) {
	c := NewConverter(Format{SampleRate: 48000, Channels: 6, BytesPerSample: 2})
	pcm := make([]byte, 0, 6*2)
	for ch := 0; ch < 6; ch++ {
		v := int16(0)
		if ch == 0 {
			v = 10000
		}
		pcm = append(pcm, byte(v), byte(v>>8))
	}
	got := c.Write(pcm)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0] == 0 {
		t.Errorf("left channel = 0, want non-zero")
	}
	for i, s := range got {
		if s > 32767 || s < -32768 {
			t.Errorf("sample %d = %d out of range", i, s)
		}
	}
}

func TestConverterInt24(t *testing.T) {
	c := NewConverter(Format{SampleRate: 48000, Channels: 1, BytesPerSample: 3})
	got := c.Write([]byte{0x00, 0x40, 0x00}) // 16384 / 8388608 * 32768 = 64
	if len(got) != 1 || got[0] != 64 {
		t.Fatalf("got %v, want [64]", got)
	}
}

func TestConverterClamps(t *testing.T) {
	c := NewConverter(Format{SampleRate: 48000, Channels: 1, BytesPerSample: 4, Float: true})
	pcm := make([]byte, 0, 8)
	for _, v := range []float32{2.0, -2.0} {
		bits := math.Float32bits(v)
		pcm = append(pcm, byte(bits), byte(bits>>8), byte(bits>>16), byte(bits>>24))
	}
	got := c.Write(pcm)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0] < 32767 || got[1] > -32767 {
		t.Fatalf("got %v, want clipped positive and negative", got)
	}
}

func TestConverterUnsigned8BitPCM(t *testing.T) {
	c := NewConverter(Format{SampleRate: 48000, Channels: 1, BytesPerSample: 1})
	got := c.Write([]byte{128, 255, 0})
	want := []int16{0, 32512, -32768}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sample %d = %d, want %d", i, got[i], want[i])
		}
	}
}
