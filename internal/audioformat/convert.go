package audioformat

import (
	"encoding/binary"
	"math"
)

const Rate = 48000

type Format struct {
	SampleRate     int
	Channels       int
	BytesPerSample int
	Float          bool
}

func OutputChannels(inChannels int) int {
	if inChannels == 1 {
		return 1
	}
	return 2
}

// Converter turns interleaved PCM blocks into 48 kHz int16 with stable phase.
type Converter struct {
	f     Format
	outCh int
	step  float64
	buf   []float64
	pos   float64
}

func NewConverter(f Format) *Converter {
	outCh := OutputChannels(f.Channels)
	step := 1.0
	if f.SampleRate > 0 && f.SampleRate != Rate {
		step = float64(f.SampleRate) / float64(Rate)
	}
	return &Converter{f: f, outCh: outCh, step: step}
}

func (c *Converter) Write(pcm []byte) []int16 {
	frameBytes := c.f.Channels * c.f.BytesPerSample
	for off := 0; off+frameBytes <= len(pcm); off += frameBytes {
		if c.outCh == 1 {
			c.buf = append(c.buf, c.sample(pcm[off:off+c.f.BytesPerSample]))
			continue
		}
		var l, r float64
		var even, odd int
		for ch := 0; ch < c.f.Channels; ch++ {
			s := c.sample(pcm[off+ch*c.f.BytesPerSample : off+(ch+1)*c.f.BytesPerSample])
			if ch%2 == 0 {
				l += s
				even++
			} else {
				r += s
				odd++
			}
		}
		if even == 0 {
			l = r
			even = odd
		}
		if odd == 0 {
			r = l
			odd = even
		}
		c.buf = append(c.buf, l/float64(even), r/float64(odd))
	}

	nAvail := len(c.buf) / c.outCh
	out := make([]int16, 0)
	for {
		i := int(c.pos)
		frac := c.pos - float64(i)
		if frac == 0 {
			if i >= nAvail {
				break
			}
		} else if i+1 >= nAvail {
			break
		}
		for ch := 0; ch < c.outCh; ch++ {
			v := c.buf[i*c.outCh+ch]
			if frac != 0 {
				v = v*(1-frac) + c.buf[(i+1)*c.outCh+ch]*frac
			}
			out = append(out, toInt16(v))
		}
		c.pos += c.step
	}

	drop := int(c.pos)
	if drop > 0 {
		if drop > nAvail {
			drop = nAvail
		}
		rest := c.buf[drop*c.outCh:]
		c.buf = append([]float64(nil), rest...)
		c.pos -= float64(drop)
	}
	return out
}

func (c *Converter) sample(b []byte) float64 {
	switch {
	case c.f.Float && len(b) >= 4:
		return float64(math.Float32frombits(binary.LittleEndian.Uint32(b)))
	case c.f.BytesPerSample == 1:
		// Windows 8-bit PCM is unsigned with 128 as zero.
		return float64(int(b[0])-128) / 128
	case c.f.BytesPerSample == 2:
		return float64(int16(binary.LittleEndian.Uint16(b))) / 32768
	case c.f.BytesPerSample == 3:
		v := int32(b[0]) | int32(b[1])<<8 | int32(b[2])<<16
		if v&0x800000 != 0 {
			v |= ^0xFFFFFF
		}
		return float64(v) / 8388608
	case c.f.BytesPerSample == 4:
		return float64(int32(binary.LittleEndian.Uint32(b))) / 2147483648
	}
	return 0
}

func toInt16(v float64) int16 {
	s := v * 32768
	if s > 32767 {
		return 32767
	}
	if s < -32768 {
		return -32768
	}
	return int16(s)
}
