package audioformat

const FrameSamples = 960

// Framer cuts a sample stream into fixed 20 ms interleaved blocks.
type Framer struct {
	channels int
	pending  []int16
}

func NewFramer(channels int) *Framer {
	return &Framer{channels: channels}
}

func (f *Framer) Push(samples []int16, emit func(frame []int16)) {
	f.pending = append(f.pending, samples...)
	size := FrameSamples * f.channels
	for len(f.pending) >= size {
		frame := append([]int16(nil), f.pending[:size]...)
		f.pending = f.pending[size:]
		emit(frame)
	}
	if len(f.pending) == 0 {
		f.pending = nil
	} else {
		f.pending = append([]int16(nil), f.pending...)
	}
}

func (f *Framer) Pending() int { return len(f.pending) }

func SilentFrame(channels int) []int16 {
	return make([]int16, FrameSamples*channels)
}
