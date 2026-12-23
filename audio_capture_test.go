package main

import (
	"testing"

	"github.com/moutend/go-wca/pkg/wca"
	"github.com/willywotz/fivem/internal/audioformat"
)

func extensibleRaw(guid []byte) []byte {
	raw := make([]byte, 40)
	copy(raw[24:40], guid)
	return raw
}

func TestCaptureFormatPlain(t *testing.T) {
	wfx := &wca.WAVEFORMATEX{WFormatTag: 1, NChannels: 2, NSamplesPerSec: 44100, WBitsPerSample: 16}
	f, err := captureFormat(wfx, nil)
	if err != nil {
		t.Fatalf("captureFormat: %v", err)
	}
	if f.SampleRate != 44100 || f.Channels != 2 || f.BytesPerSample != 2 || f.Float {
		t.Fatalf("format = %+v", f)
	}
}

func TestCaptureFormatExtensible(t *testing.T) {
	wfx := &wca.WAVEFORMATEX{WFormatTag: 0xFFFE, NChannels: 2, NSamplesPerSec: 48000, WBitsPerSample: 32, CbSize: 22}
	f, err := captureFormat(wfx, extensibleRaw(ksFloat))
	if err != nil {
		t.Fatalf("float: %v", err)
	}
	if f.SampleRate != 48000 || f.Channels != 2 || f.BytesPerSample != 4 || !f.Float {
		t.Fatalf("float format = %+v", f)
	}

	wfx.WBitsPerSample = 16
	f, err = captureFormat(wfx, extensibleRaw(ksPCM))
	if err != nil {
		t.Fatalf("pcm: %v", err)
	}
	if f.BytesPerSample != 2 || f.Float {
		t.Fatalf("pcm format = %+v", f)
	}
}

func TestCaptureFormatRejectsBadInput(t *testing.T) {
	badGUID := extensibleRaw(make([]byte, 16))
	wfx := &wca.WAVEFORMATEX{WFormatTag: 0xFFFE, NChannels: 2, NSamplesPerSec: 48000, WBitsPerSample: 16, CbSize: 22}
	if _, err := captureFormat(wfx, badGUID); err == nil {
		t.Error("bad GUID: want error")
	}
	if _, err := captureFormat(wfx, extensibleRaw(ksPCM)[:30]); err == nil {
		t.Error("short raw: want error")
	}

	plain := &wca.WAVEFORMATEX{WFormatTag: 1, NChannels: 1, NSamplesPerSec: 48000, WBitsPerSample: 12}
	if _, err := captureFormat(plain, nil); err == nil {
		t.Error("12-bit: want error")
	}
	float8 := &wca.WAVEFORMATEX{WFormatTag: 3, NChannels: 1, NSamplesPerSec: 48000, WBitsPerSample: 8}
	if _, err := captureFormat(float8, nil); err == nil {
		t.Error("8-bit float: want error")
	}
}

func TestSilentBlock(t *testing.T) {
	got := silentBlock(audioformat.Format{Channels: 1, BytesPerSample: 1}, 3)
	for i, b := range got {
		if b != 128 {
			t.Fatalf("byte %d = %d, want 128", i, b)
		}
	}
	zeros := silentBlock(audioformat.Format{Channels: 1, BytesPerSample: 2}, 4)
	for i, b := range zeros {
		if b != 0 {
			t.Fatalf("byte %d = %d, want 0", i, b)
		}
	}
}
