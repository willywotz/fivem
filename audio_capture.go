package main

import (
	"bytes"
	"fmt"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
	"github.com/willywotz/fivem/internal/audioformat"
	"github.com/willywotz/fivem/internal/audiosignal"
)

// deviceID calls IMMDevice::GetId and checks the HRESULT before reading the
// returned string; go-wca's wrapper dereferences NULL on error.
func deviceID(mmd *wca.IMMDevice) (string, error) {
	var ptr uintptr
	hr, _, _ := syscall.Syscall(
		mmd.VTable().GetId,
		2,
		uintptr(unsafe.Pointer(mmd)),
		uintptr(unsafe.Pointer(&ptr)),
		0)
	if hr != 0 {
		return "", ole.NewError(hr)
	}
	if ptr == 0 {
		return "", fmt.Errorf("get device id: nil string")
	}
	defer ole.CoTaskMemFree(ptr)
	var us []uint16
	for i := uintptr(0); ; i++ {
		u := *(*uint16)(unsafe.Pointer(ptr + 2*i))
		if u == 0 {
			break
		}
		us = append(us, u)
	}
	return syscall.UTF16ToString(us), nil
}

// listAudioEndpoints lists active capture and render endpoints. The caller owns
// the COM apartment on this thread.
func listAudioEndpoints() ([]audiosignal.Source, error) {
	var mmde *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_ALL, wca.IID_IMMDeviceEnumerator, &mmde); err != nil {
		return nil, fmt.Errorf("create MMDeviceEnumerator: %w", err)
	}
	defer mmde.Release()

	flows := []struct {
		flow uint32
		kind string
	}{
		{wca.ECapture, "input"},
		{wca.ERender, "output"},
	}

	var sources []audiosignal.Source
	for _, f := range flows {
		defaultID := defaultEndpointID(mmde, f.flow)

		var mdc *wca.IMMDeviceCollection
		if err := mmde.EnumAudioEndpoints(f.flow, wca.DEVICE_STATE_ACTIVE, &mdc); err != nil {
			continue
		}
		var count uint32
		if err := mdc.GetCount(&count); err != nil {
			mdc.Release()
			continue
		}
		for i := uint32(0); i < count; i++ {
			var mmd *wca.IMMDevice
			if err := mdc.Item(i, &mmd); err != nil {
				continue
			}
			id, errID := deviceID(mmd)

			var name string
			var ps *wca.IPropertyStore
			if err := mmd.OpenPropertyStore(wca.STGM_READ, &ps); err == nil {
				var pv wca.PROPVARIANT
				if err := ps.GetValue(&wca.PKEY_Device_FriendlyName, &pv); err == nil &&
					pv.VT == ole.VT_LPWSTR && pv.Val != 0 {
					name = pv.String()
				}
				ps.Release()
			}
			mmd.Release()

			if errID != nil {
				continue
			}
			if name == "" {
				name = "Unknown audio device"
			}
			sources = append(sources, audiosignal.Source{
				ID:        id,
				Name:      name,
				Kind:      f.kind,
				IsDefault: id == defaultID,
			})
		}
		mdc.Release()
	}
	return sources, nil
}

func defaultEndpointID(mmde *wca.IMMDeviceEnumerator, flow uint32) string {
	var mmd *wca.IMMDevice
	if err := mmde.GetDefaultAudioEndpoint(flow, wca.ECommunications, &mmd); err != nil {
		return ""
	}
	defer mmd.Release()
	id, err := deviceID(mmd)
	if err != nil {
		return ""
	}
	return id
}

// findAudioDevice finds an active endpoint by ID. go-wca's GetDevice is
// E_NOTIMPL, so enumerate instead.
func findAudioDevice(mmde *wca.IMMDeviceEnumerator, endpointID string) (*wca.IMMDevice, error) {
	var mdc *wca.IMMDeviceCollection
	if err := mmde.EnumAudioEndpoints(wca.EAll, wca.DEVICE_STATE_ACTIVE, &mdc); err != nil {
		return nil, fmt.Errorf("enumerate audio endpoints: %w", err)
	}
	defer mdc.Release()

	var count uint32
	if err := mdc.GetCount(&count); err != nil {
		return nil, fmt.Errorf("get device count: %w", err)
	}
	for i := uint32(0); i < count; i++ {
		var mmd *wca.IMMDevice
		if err := mdc.Item(i, &mmd); err != nil {
			continue
		}
		id, err := deviceID(mmd)
		if err == nil && id == endpointID {
			return mmd, nil
		}
		mmd.Release()
	}
	return nil, fmt.Errorf("audio endpoint %q not found", endpointID)
}

var (
	ksPCM   = []byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}
	ksFloat = []byte{0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}
)

func captureFormat(wfx *wca.WAVEFORMATEX, raw []byte) (audioformat.Format, error) {
	if wfx == nil {
		return audioformat.Format{}, fmt.Errorf("nil mix format")
	}
	tag := uint32(wfx.WFormatTag)
	if tag == 0xFFFE {
		if len(raw) < 40 {
			return audioformat.Format{}, fmt.Errorf("WAVEFORMATEXTENSIBLE too short: %d bytes", len(raw))
		}
		guid := raw[24:40]
		switch {
		case bytes.Equal(guid, ksPCM):
			tag = 1
		case bytes.Equal(guid, ksFloat):
			tag = 3
		default:
			return audioformat.Format{}, fmt.Errorf("unsupported audio subformat %x", guid)
		}
	}
	if tag != 1 && tag != 3 {
		return audioformat.Format{}, fmt.Errorf("unsupported audio format tag %#x", tag)
	}
	bps := int(wfx.WBitsPerSample / 8)
	if wfx.NChannels == 0 || wfx.NSamplesPerSec == 0 || wfx.WBitsPerSample == 0 || wfx.WBitsPerSample%8 != 0 || bps < 1 || bps > 4 {
		return audioformat.Format{}, fmt.Errorf("unsupported audio format: channels=%d rate=%d bits=%d", wfx.NChannels, wfx.NSamplesPerSec, wfx.WBitsPerSample)
	}
	if tag == 3 && bps != 4 {
		return audioformat.Format{}, fmt.Errorf("unsupported float sample size: %d bytes", bps)
	}
	return audioformat.Format{
		SampleRate:     int(wfx.NSamplesPerSec),
		Channels:       int(wfx.NChannels),
		BytesPerSample: bps,
		Float:          tag == 3,
	}, nil
}

type audioCapture struct {
	cc         *wca.IAudioCaptureClient
	ac         *wca.IAudioClient
	mmd        *wca.IMMDevice
	format     audioformat.Format
	blockAlign int
	closed     bool
}

func openAudioCapture(endpointID string, loopback bool) (*audioCapture, error) {
	var mmde *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_ALL, wca.IID_IMMDeviceEnumerator, &mmde); err != nil {
		return nil, fmt.Errorf("create MMDeviceEnumerator: %w", err)
	}
	defer mmde.Release()

	mmd, err := findAudioDevice(mmde, endpointID)
	if err != nil {
		return nil, err
	}

	var ac *wca.IAudioClient
	if err := mmd.Activate(wca.IID_IAudioClient, wca.CLSCTX_ALL, nil, &ac); err != nil {
		mmd.Release()
		return nil, fmt.Errorf("activate IAudioClient: %w", err)
	}

	var wfx *wca.WAVEFORMATEX
	if err := ac.GetMixFormat(&wfx); err != nil {
		ac.Release()
		mmd.Release()
		return nil, fmt.Errorf("get mix format: %w", err)
	}
	defer ole.CoTaskMemFree(uintptr(unsafe.Pointer(wfx)))

	rawLen := 18
	if wfx.WFormatTag == 0xFFFE {
		rawLen = 18 + int(wfx.CbSize)
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(wfx)), rawLen)
	format, err := captureFormat(wfx, raw)
	if err != nil {
		ac.Release()
		mmd.Release()
		return nil, err
	}

	var flags uint32
	if loopback {
		flags = wca.AUDCLNT_STREAMFLAGS_LOOPBACK
	}
	if err := ac.Initialize(wca.AUDCLNT_SHAREMODE_SHARED, flags, 2_000_000, 0, wfx, nil); err != nil {
		ac.Release()
		mmd.Release()
		return nil, fmt.Errorf("initialize audio client: %w", err)
	}

	var cc *wca.IAudioCaptureClient
	if err := ac.GetService(wca.IID_IAudioCaptureClient, &cc); err != nil {
		ac.Release()
		mmd.Release()
		return nil, fmt.Errorf("get capture service: %w", err)
	}
	if err := ac.Start(); err != nil {
		cc.Release()
		ac.Release()
		mmd.Release()
		return nil, fmt.Errorf("start audio client: %w", err)
	}

	return &audioCapture{
		cc:         cc,
		ac:         ac,
		mmd:        mmd,
		format:     format,
		blockAlign: format.Channels * format.BytesPerSample,
	}, nil
}

func (c *audioCapture) Format() audioformat.Format { return c.format }

// silentBlock returns a silent buffer; unsigned 8-bit PCM uses 128 as zero.
func silentBlock(f audioformat.Format, n int) []byte {
	out := make([]byte, n)
	if f.BytesPerSample == 1 && !f.Float {
		for i := range out {
			out[i] = 128
		}
	}
	return out
}

func (c *audioCapture) Read() ([]byte, bool, error) {
	if c.closed {
		return nil, false, fmt.Errorf("capture closed")
	}
	var next uint32
	if err := c.cc.GetNextPacketSize(&next); err != nil {
		return nil, false, fmt.Errorf("get next packet size: %w", err)
	}
	if next == 0 {
		return nil, false, nil
	}
	var (
		data   *byte
		frames uint32
		flags  uint32
		devPos uint64
		qpcPos uint64
	)
	if err := c.cc.GetBuffer(&data, &frames, &flags, &devPos, &qpcPos); err != nil {
		return nil, false, fmt.Errorf("get buffer: %w", err)
	}
	n := int(frames) * c.blockAlign
	var out []byte
	if flags&wca.AUDCLNT_BUFFERFLAGS_SILENT != 0 || data == nil {
		out = silentBlock(c.format, n)
	} else {
		out = append([]byte(nil), unsafe.Slice(data, n)...)
	}
	if err := c.cc.ReleaseBuffer(frames); err != nil {
		return nil, false, fmt.Errorf("release buffer: %w", err)
	}
	return out, true, nil
}

func (c *audioCapture) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	var err error
	if c.ac != nil {
		err = c.ac.Stop()
	}
	if c.cc != nil {
		c.cc.Release()
	}
	if c.ac != nil {
		c.ac.Release()
	}
	if c.mmd != nil {
		c.mmd.Release()
	}
	return err
}
