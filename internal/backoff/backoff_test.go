package backoff

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	max := 30 * time.Second
	want := []time.Duration{
		1 * time.Second,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
		30 * time.Second,
	}
	var cur time.Duration
	for i, w := range want {
		cur = Next(cur, max)
		if cur != w {
			t.Fatalf("step %d: got %v, want %v", i, cur, w)
		}
	}
}

func TestNextEdgeCases(t *testing.T) {
	if got := Next(-5*time.Second, 10*time.Second); got != time.Second {
		t.Fatalf("negative cur = %v, want 1s", got)
	}
	if got := Next(100*time.Millisecond, 10*time.Second); got != time.Second {
		t.Fatalf("sub-second cur = %v, want 1s", got)
	}
	if got := Next(0, 500*time.Millisecond); got != 500*time.Millisecond {
		t.Fatalf("small max = %v, want 500ms", got)
	}
	if got := Next(2*time.Second, 0); got != 4*time.Second {
		t.Fatalf("no max = %v, want 4s", got)
	}
}
