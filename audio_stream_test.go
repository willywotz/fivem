package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/willywotz/fivem/internal/audioformat"
)

type fakeSource struct {
	format audioformat.Format
	mu     sync.Mutex
	reads  [][]byte
	err    error
}

func (f *fakeSource) Format() audioformat.Format { return f.format }

func (f *fakeSource) Read() ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, false, f.err
	}
	if len(f.reads) == 0 {
		return nil, false, nil
	}
	pcm := f.reads[0]
	f.reads = f.reads[1:]
	return pcm, true, nil
}

func TestAudioSenderSilenceFrames(t *testing.T) {
	src := &fakeSource{format: audioformat.Format{SampleRate: 48000, Channels: 1, BytesPerSample: 2}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var packets [][]byte
	sender, err := newAudioSender(src, func(p []byte) error {
		mu.Lock()
		packets = append(packets, append([]byte(nil), p...))
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("newAudioSender: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- sender.Run(ctx) }()

	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		mu.Lock()
		n := len(packets)
		mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("packets = %d after 500ms, want >= 2", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(packets) < 2 {
		t.Fatalf("packets = %d, want >= 2", len(packets))
	}
	for i, p := range packets {
		if len(p) == 0 {
			t.Errorf("packet %d is empty", i)
		}
	}
}

func TestAudioSenderReadError(t *testing.T) {
	boom := errors.New("boom")
	src := &fakeSource{format: audioformat.Format{SampleRate: 48000, Channels: 1, BytesPerSample: 2}, err: boom}
	sender, err := newAudioSender(src, func([]byte) error { return nil })
	if err != nil {
		t.Fatalf("newAudioSender: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- sender.Run(context.Background()) }()
	select {
	case err := <-done:
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want boom", err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Run did not return within 100ms")
	}
}

func TestAudioSenderEncodesReadPackets(t *testing.T) {
	const samples = 1920 // 40ms mono
	pcm := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		v := int16(10000)
		pcm[i*2] = byte(v)
		pcm[i*2+1] = byte(v >> 8)
	}
	src := &fakeSource{
		format: audioformat.Format{SampleRate: 48000, Channels: 1, BytesPerSample: 2},
		reads:  [][]byte{pcm},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var packets [][]byte
	sender, err := newAudioSender(src, func(p []byte) error {
		mu.Lock()
		packets = append(packets, append([]byte(nil), p...))
		n := len(packets)
		mu.Unlock()
		if n == 2 {
			cancel()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("newAudioSender: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- sender.Run(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not stop after cancel")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(packets) != 2 {
		t.Fatalf("packets = %d, want 2", len(packets))
	}
	for i, p := range packets {
		if len(p) == 0 || len(p) > 1500 {
			t.Errorf("packet %d len = %d, want 1..1500", i, len(p))
		}
	}
}
