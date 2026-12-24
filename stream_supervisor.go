package main

import (
	"context"
	"fmt"
	"image"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/willywotz/fivem/internal/stream"
	"golang.org/x/sys/windows"
)

type streamEntry struct {
	cfg stream.Config

	mu      sync.Mutex
	handle  windows.Handle
	stopCh  chan struct{}
	stopped bool
	attempt int
}

func (e *streamEntry) isStopped() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stopped
}

func (e *streamEntry) setHandle(h windows.Handle) {
	e.mu.Lock()
	e.handle = h
	e.mu.Unlock()
}

func (e *streamEntry) terminate() {
	e.mu.Lock()
	h := e.handle
	e.mu.Unlock()
	if h != 0 {
		_ = windows.TerminateProcess(h, 1)
	}
}

type localStream struct {
	mu            sync.Mutex
	cfg           stream.Config
	runner        *stream.Runner
	setCaptureCfg func(stream.Config)
	cancel        context.CancelFunc
}

type streamManager struct {
	mu         sync.Mutex
	active     map[string]*streamEntry
	local      map[string]*localStream
	job        windows.Handle
	sendJSON   func(any) error
	sendBinary func([]byte) error
	inService  bool
	wg         sync.WaitGroup
}

func newStreamManager(sendJSON func(any) error, sendBinary func([]byte) error, inService bool) *streamManager {
	m := &streamManager{
		active:     make(map[string]*streamEntry),
		local:      make(map[string]*localStream),
		sendJSON:   sendJSON,
		sendBinary: sendBinary,
		inService:  inService,
	}
	m.job = createStreamJob()
	return m
}

func createStreamJob() windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		slog.Error("failed to create stream job object", "err", err)
		return 0
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		slog.Error("failed to configure stream job object", "err", err)
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
}

func streamConfigFromRequest(req wsRequest) stream.Config {
	return stream.NormalizeConfig(stream.Config{
		StreamID:       req.StreamID,
		DisplayIndices: req.DisplayIndices,
		MaxSide:        req.MaxSide,
		FPS:            req.FPS,
		Quality:        req.Quality,
	})
}

func streamHelperArgs(cfg stream.Config) string {
	var b strings.Builder
	b.WriteString("-stream stream_id=")
	b.WriteString(cfg.StreamID)
	b.WriteString(" max_side=")
	b.WriteString(strconv.Itoa(cfg.MaxSide))
	b.WriteString(" quality=")
	b.WriteString(strconv.Itoa(cfg.Quality))
	b.WriteString(" fps=")
	b.WriteString(strconv.Itoa(cfg.FPS))
	if len(cfg.DisplayIndices) > 0 {
		b.WriteString(" displays=")
		for i, idx := range cfg.DisplayIndices {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(strconv.Itoa(idx))
		}
	}
	return b.String()
}

func nextStreamRetry(attempt int, ranFor time.Duration) (retry bool, delay time.Duration, nextAttempt int) {
	if ranFor >= 30*time.Second {
		attempt = 0
	}
	if attempt >= 3 {
		return false, 0, attempt
	}
	delay = time.Duration(1<<uint(attempt)) * time.Second
	return true, delay, attempt + 1
}

func (m *streamManager) Start(req wsRequest) {
	cfg := streamConfigFromRequest(req)
	if cfg.StreamID == "" {
		return
	}
	if m.inService {
		e := &streamEntry{cfg: cfg, stopCh: make(chan struct{})}
		m.mu.Lock()
		if old := m.active[cfg.StreamID]; old != nil {
			m.stopEntry(old)
		}
		m.active[cfg.StreamID] = e
		m.wg.Add(1)
		m.mu.Unlock()
		go m.supervise(e)
		return
	}
	m.startLocal(cfg)
}

func (m *streamManager) startLocal(cfg stream.Config) {
	m.stopLocal(cfg.StreamID)
	displays, err := listStreamDisplays()
	if err != nil {
		m.sendStreamError(cfg.StreamID, err.Error())
		return
	}
	var cfgMu sync.Mutex
	current := cfg
	capture := func(d stream.Display) (*image.RGBA, error) {
		cfgMu.Lock()
		maxSide := current.MaxSide
		cfgMu.Unlock()
		return captureStreamDisplay(d, maxSide)
	}
	machineID, _ := machineID()
	hostname, _ := os.Hostname()
	w := newFrameWriter(ShotHeader{StreamID: cfg.StreamID, MachineID: machineID, Hostname: hostname}, displays, m.sendBinary)
	runner := stream.NewRunner(cfg, displays, capture, w.Submit, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	ls := &localStream{
		cfg: cfg, runner: runner, cancel: cancel,
		setCaptureCfg: func(next stream.Config) {
			cfgMu.Lock()
			current = next
			cfgMu.Unlock()
		},
	}
	m.mu.Lock()
	m.local[cfg.StreamID] = ls
	m.mu.Unlock()

	writerErr := make(chan error, 1)
	go func() { writerErr <- w.Run(ctx) }()
	runnerErr := make(chan error, 1)
	go func() { runnerErr <- runner.Run(ctx) }()
	go func() {
		var runErr error
		select {
		case runErr = <-runnerErr:
		case runErr = <-writerErr:
		case <-ctx.Done():
		}
		cancel()
		finalErr := ""
		if runErr != nil {
			finalErr = runErr.Error()
		}
		_ = w.SendFinal(finalErr)
		m.mu.Lock()
		if m.local[cfg.StreamID] == ls {
			delete(m.local, cfg.StreamID)
		}
		m.mu.Unlock()
		if runErr != nil {
			m.sendStreamError(cfg.StreamID, runErr.Error())
		}
	}()
}

func (m *streamManager) sendStreamError(streamID, message string) {
	if m.sendJSON == nil {
		return
	}
	if err := m.sendJSON(map[string]any{"action": "stream_error", "stream_id": streamID, "message": message}); err != nil {
		slog.Error("failed to send stream error", "err", err)
	}
}

func (m *streamManager) Update(req wsRequest) {
	cfg := streamConfigFromRequest(req)
	m.mu.Lock()
	ls := m.local[cfg.StreamID]
	m.mu.Unlock()
	if ls == nil {
		return
	}
	ls.mu.Lock()
	ls.cfg = cfg
	runner := ls.runner
	setCfg := ls.setCaptureCfg
	ls.mu.Unlock()
	if setCfg != nil {
		setCfg(cfg)
	}
	if runner != nil {
		runner.Update(cfg)
	}
}

func (m *streamManager) stopLocal(streamID string) {
	m.mu.Lock()
	ls := m.local[streamID]
	delete(m.local, streamID)
	m.mu.Unlock()
	if ls != nil {
		ls.cancel()
	}
}

func (m *streamManager) Stop(streamID string) {
	if streamID == "" {
		return
	}
	if !m.inService {
		m.stopLocal(streamID)
		return
	}
	m.mu.Lock()
	e := m.active[streamID]
	delete(m.active, streamID)
	m.mu.Unlock()
	if e != nil {
		m.stopEntry(e)
	}
}

func (m *streamManager) stopEntry(e *streamEntry) {
	e.mu.Lock()
	if !e.stopped {
		e.stopped = true
		close(e.stopCh)
	}
	e.mu.Unlock()
	e.terminate()
}

func (m *streamManager) Close() {
	m.mu.Lock()
	entries := make([]*streamEntry, 0, len(m.active))
	for id, e := range m.active {
		entries = append(entries, e)
		delete(m.active, id)
	}
	locals := make([]*localStream, 0, len(m.local))
	for id, ls := range m.local {
		locals = append(locals, ls)
		delete(m.local, id)
	}
	m.mu.Unlock()
	for _, e := range entries {
		m.stopEntry(e)
	}
	for _, ls := range locals {
		ls.cancel()
	}
	m.wg.Wait()
	m.mu.Lock()
	job := m.job
	m.job = 0
	m.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

func (m *streamManager) supervise(e *streamEntry) {
	defer m.wg.Done()
	for {
		if e.isStopped() {
			return
		}
		sessionID := windows.WTSGetActiveConsoleSessionId()
		exe, err := os.Executable()
		started := time.Now()
		if err == nil && sessionID == 0xFFFFFFFF {
			err = fmt.Errorf("no active console session")
		}
		if err == nil {
			cmd := `"` + exe + `" ` + streamHelperArgs(e.cfg)
			handle, done, _, startErr := startInUserSessionPipe(cmd, false, m.job)
			err = startErr
			if startErr == nil {
				e.setHandle(handle)
				stopped := false
				if e.isStopped() {
					_ = windows.TerminateProcess(handle, 1)
					stopped = true
				} else {
					stopped = waitStreamProcess(handle, done, e.stopCh, sessionID)
				}
				e.setHandle(0)
				_ = windows.CloseHandle(handle)
				if stopped || e.isStopped() {
					return
				}
			}
		}
		if e.isStopped() {
			return
		}
		retry, delay, next := nextStreamRetry(e.attempt, time.Since(started))
		e.attempt = next
		if !retry {
			m.mu.Lock()
			if m.active[e.cfg.StreamID] == e {
				delete(m.active, e.cfg.StreamID)
			}
			m.mu.Unlock()
			m.sendStreamError(e.cfg.StreamID, "stream helper failed")
			return
		}
		if err != nil {
			slog.Error("stream helper start failed", "err", err)
		}
		select {
		case <-e.stopCh:
			return
		case <-time.After(delay):
		}
	}
}

// waitStreamProcess returns true when the stream was stopped.
func waitStreamProcess(handle windows.Handle, done <-chan struct{}, stop <-chan struct{}, sessionID uint32) bool {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-done:
			return false
		case <-stop:
			_ = windows.TerminateProcess(handle, 1)
			return true
		case <-t.C:
			if windows.WTSGetActiveConsoleSessionId() != sessionID {
				_ = windows.TerminateProcess(handle, 1)
			}
		}
	}
}
