package main

import (
	"fmt"

	"github.com/moutend/go-wca/pkg/wca"
	"github.com/willywotz/fivem/internal/audiosignal"
)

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
			var id string
			errID := mmd.GetId(&id)

			var name string
			var ps *wca.IPropertyStore
			if err := mmd.OpenPropertyStore(wca.STGM_READ, &ps); err == nil {
				var pv wca.PROPVARIANT
				if err := ps.GetValue(&wca.PKEY_Device_FriendlyName, &pv); err == nil {
					name = pv.String()
				}
				ps.Release()
			}
			mmd.Release()

			if errID != nil {
				continue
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
	var id string
	if err := mmd.GetId(&id); err != nil {
		return ""
	}
	return id
}
