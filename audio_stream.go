package main

import (
	"context"
	"fmt"
	"time"

	"github.com/thesyncim/gopus"
	"github.com/willywotz/fivem/internal/audioformat"
)

type pcmSource interface {
	Format() audioformat.Format
	Read() ([]byte, bool, error)
}

type audioSender struct {
	src       pcmSource
	enc       *gopus.Encoder
	conv      *audioformat.Converter
	framer    *audioformat.Framer
	write     func([]byte) error
	outCh     int
	buf       []byte
	lastFrame time.Time
}

func newAudioSender(src pcmSource, write func([]byte) error) (*audioSender, error) {
	outCh := audioformat.OutputChannels(src.Format().Channels)
	enc, err := gopus.NewEncoder(gopus.EncoderConfig{
		SampleRate:  audioformat.Rate,
		Channels:    outCh,
		Application: gopus.ApplicationAudio,
	})
	if err != nil {
		return nil, fmt.Errorf("create opus encoder: %w", err)
	}
	if err := enc.SetBitrate(64000); err != nil {
		return nil, fmt.Errorf("set opus bitrate: %w", err)
	}
	return &audioSender{
		src:    src,
		enc:    enc,
		conv:   audioformat.NewConverter(src.Format()),
		framer: audioformat.NewFramer(outCh),
		write:  write,
		outCh:  outCh,
		buf:    make([]byte, 1500),
	}, nil
}

func (s *audioSender) Run(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	emit := func(frame []int16) error {
		n, err := s.enc.EncodeInt16(frame, s.buf)
		if err != nil {
			return fmt.Errorf("encode opus frame: %w", err)
		}
		if n == 0 {
			return nil
		}
		packet := append([]byte(nil), s.buf[:n]...)
		if err := s.write(packet); err != nil {
			return fmt.Errorf("write opus packet: %w", err)
		}
		s.lastFrame = time.Now()
		return nil
	}

	emitErr := error(nil)
	push := func(samples []int16) error {
		emitErr = nil
		s.framer.Push(samples, func(frame []int16) {
			if emitErr == nil {
				emitErr = emit(frame)
			}
		})
		return emitErr
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if ctx.Err() != nil {
				return nil
			}
			produced := false
			for {
				pcm, ok, err := s.src.Read()
				if err != nil {
					return fmt.Errorf("read pcm: %w", err)
				}
				if !ok {
					break
				}
				produced = true
				if err := push(s.conv.Write(pcm)); err != nil {
					return err
				}
			}
			if !produced && (s.lastFrame.IsZero() || time.Since(s.lastFrame) >= 20*time.Millisecond) {
				if err := push(audioformat.SilentFrame(s.outCh)); err != nil {
					return err
				}
			}
		}
	}
}
