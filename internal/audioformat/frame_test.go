package audioformat

import "testing"

func TestFramerEmits20msFrames(t *testing.T) {
	f := NewFramer(1)
	var frames [][]int16
	emit := func(frame []int16) { frames = append(frames, frame) }

	f.Push(make([]int16, 959), emit)
	if len(frames) != 0 {
		t.Fatalf("frames = %d, want 0", len(frames))
	}
	if f.Pending() != 959 {
		t.Fatalf("pending = %d, want 959", f.Pending())
	}

	f.Push(make([]int16, 1), emit)
	if len(frames) != 1 || len(frames[0]) != 960 {
		t.Fatalf("after 1 sample: %d frames, first len %d; want 1 frame of 960", len(frames), frameLen(frames))
	}

	frames = nil
	f.Push(make([]int16, 1920), emit)
	if len(frames) != 2 {
		t.Fatalf("frames = %d, want 2", len(frames))
	}
	for i, fr := range frames {
		if len(fr) != 960 {
			t.Errorf("frame %d len = %d, want 960", i, len(fr))
		}
	}
}

func frameLen(frames [][]int16) int {
	if len(frames) == 0 {
		return 0
	}
	return len(frames[0])
}

func TestFramerStereo(t *testing.T) {
	f := NewFramer(2)
	var frames [][]int16
	f.Push(make([]int16, 5000), func(frame []int16) { frames = append(frames, frame) })
	if len(frames) != 2 {
		t.Fatalf("frames = %d, want 2", len(frames))
	}
	for i, fr := range frames {
		if len(fr) != 1920 {
			t.Errorf("frame %d len = %d, want 1920", i, len(fr))
		}
	}
	if f.Pending() != 1160 {
		t.Fatalf("pending = %d, want 1160", f.Pending())
	}
}

func TestSilentFrame(t *testing.T) {
	fr := SilentFrame(2)
	if len(fr) != 1920 {
		t.Fatalf("len = %d, want 1920", len(fr))
	}
	for i, s := range fr {
		if s != 0 {
			t.Fatalf("sample %d = %d, want 0", i, s)
		}
	}
}
