package main

import (
	"encoding/json"
	"log/slog"
	"os"
	"runtime"
	"time"

	ole "github.com/go-ole/go-ole"
	"github.com/gorilla/websocket"
	"github.com/willywotz/fivem/internal/audiosignal"
	"golang.org/x/sys/windows"
)

const audioMutexName = `Global\FiveMToolsAudio`

func acquireAudioInstanceMutex() (windows.Handle, bool) {
	name, _ := windows.UTF16PtrFromString(audioMutexName)
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil {
		slog.Error("failed to create audio mutex", "err", err)
		return 0, false
	}
	ev, err := windows.WaitForSingleObject(h, 0)
	if err != nil || ev != windows.WAIT_OBJECT_0 {
		_ = windows.CloseHandle(h)
		return 0, false
	}
	return h, true
}

func runAudioHelper() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Same COM tolerances as audioWorker.
	const sFalse, rpcChangedMode = uintptr(0x00000001), uintptr(0x80010106)
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		code := uintptr(0)
		if oleErr, ok := err.(*ole.OleError); ok {
			code = oleErr.Code()
		}
		if code != sFalse && code != rpcChangedMode {
			slog.Error("failed to initialize COM", "err", err)
			os.Exit(1)
		}
	}
	defer ole.CoUninitialize()

	if h, ok := acquireAudioInstanceMutex(); !ok {
		slog.Error("audio helper already running")
		os.Exit(0)
	} else {
		defer func() { _ = windows.CloseHandle(h) }()
	}

	for {
		runAudioHelperSession()
		time.Sleep(5 * time.Second)
	}
}

func runAudioHelperSession() {
	base := GetTxt("base_url", "http://localhost:8080")
	wsURL, err := audiosignal.WSURL(base)
	if err != nil {
		slog.Error("invalid base_url for audio helper", "err", err)
		return
	}
	machineID, err := machineID()
	if err != nil {
		slog.Error("failed to get machine id", "err", err)
		return
	}

	dialer := websocket.Dialer{HandshakeTimeout: 45 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		slog.Error("audio helper dial failed", "err", err)
		return
	}
	defer func() { _ = conn.Close() }()

	if err := conn.WriteJSON(audiosignal.Signal{Action: "audio_register", MachineID: machineID}); err != nil {
		slog.Error("audio register failed", "err", err)
		return
	}

	const readTimeout = 30 * time.Second
	_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(time.Second))
	})

	readErr := make(chan error, 1)
	go func() {
		for {
			mt, p, err := conn.ReadMessage()
			if err != nil {
				readErr <- err
				return
			}
			if mt != websocket.TextMessage {
				continue
			}
			var sig audiosignal.Signal
			if json.Unmarshal(p, &sig) == nil && len(sig.Action) >= 6 && sig.Action[:6] == "audio_" {
				// Offer/ICE/stop handling is added by the WebRTC task.
				continue
			}
		}
	}()

	poll := time.NewTicker(5 * time.Second)
	defer poll.Stop()
	var last []audiosignal.Source
	pollSources := func() {
		next, err := listAudioEndpoints()
		if err != nil {
			slog.Error("failed to list audio endpoints", "err", err)
			return
		}
		if !audiosignal.SourcesChanged(last, next) {
			return
		}
		if err := conn.WriteJSON(audiosignal.Signal{Action: "audio_sources", MachineID: machineID, Sources: next}); err != nil {
			slog.Error("failed to send audio sources", "err", err)
			return
		}
		last = next
	}
	pollSources()

	for {
		select {
		case err := <-readErr:
			slog.Error("audio helper read failed", "err", err)
			return
		case <-poll.C:
			pollSources()
		}
	}
}
