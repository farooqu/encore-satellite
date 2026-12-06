package mobile

import (
	"sync/atomic"
	"testing"

	"github.com/farooqu/encore-satellite/backends/esphome/controls"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
)

type testAdbHost struct {
	usb, wireless atomic.Int32
	reject        atomic.Bool
	commands      atomic.Int32
}

func (a *testAdbHost) AdbState(wireless bool) int32 {
	if wireless {
		return a.wireless.Load()
	}
	return a.usb.Load()
}

func (a *testAdbHost) SetAdbEnabled(wireless, enabled bool) {
	a.commands.Add(1)
	if a.reject.Load() {
		return
	}
	setting := &a.usb
	if wireless {
		setting = &a.wireless
	}
	var state int32
	if enabled {
		state = 1
	}
	setting.Store(state)
}

func TestDeviceOwnerADBSwitches(t *testing.T) {
	for _, tc := range []struct {
		name          string
		usb, wireless int32
	}{
		{"unmanaged", -1, -1},
		{"usb only", 0, -1},
		{"both transports", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Open(t.TempDir(), silentOutput{})
			if err != nil {
				t.Fatal(err)
			}
			host := &testAdbHost{}
			host.usb.Store(tc.usb)
			host.wireless.Store(tc.wireless)
			if err := r.ConfigureAdb(host); err != nil {
				t.Fatal(err)
			}
			psk := esphome.PSK{8, 7, 6}
			r.config.Key = psk.String()
			if err := r.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			send, receive := noisePeer(t, "127.0.0.1:6053", psk)
			usb, wireless := controls.USBADB.Key(), controls.WirelessADB.Key()
			send(&api.ListEntitiesRequest{})
			listed := map[uint32]string{}
		listing:
			for {
				switch msg := receive().(type) {
				case *api.ListEntitiesSwitchResponse:
					listed[msg.Key] = msg.ObjectId
				case *api.ListEntitiesDoneResponse:
					break listing
				}
			}
			if (listed[usb] == "usb_adb") != (tc.usb >= 0) || (listed[wireless] == "wireless_adb") != (tc.wireless >= 0) {
				t.Fatalf("ADB switches listed: %v", listed)
			}
			for key, available := range map[uint32]bool{usb: tc.usb >= 0, wireless: tc.wireless >= 0} {
				if !available {
					send(&api.SwitchCommandRequest{Key: key, State: true})
				}
			}
			send(&api.PingRequest{})
			if _, ok := receive().(*api.PingResponse); !ok || host.commands.Load() != 0 {
				t.Fatal("unavailable switch accepted a command")
			}
			if tc.wireless < 0 {
				return
			}
			expect := func(wantUSB, wantWireless bool) {
				t.Helper()
				got := map[uint32]bool{}
				for len(got) < 2 {
					if msg, ok := receive().(*api.SwitchStateResponse); ok && (msg.Key == usb || msg.Key == wireless) {
						if msg.MissingState {
							t.Fatalf("ADB switch has no state: %v", msg)
						}
						got[msg.Key] = msg.State
					}
				}
				if got[usb] != wantUSB || got[wireless] != wantWireless {
					t.Fatalf("ADB USB=%v wireless=%v, want %v and %v", got[usb], got[wireless], wantUSB, wantWireless)
				}
			}
			send(&api.SubscribeStatesRequest{})
			expect(false, false)
			send(&api.SwitchCommandRequest{Key: usb, State: true})
			expect(true, false)
			host.reject.Store(true)
			send(&api.SwitchCommandRequest{Key: wireless, State: true})
			expect(true, false)
			host.reject.Store(false)
			send(&api.SwitchCommandRequest{Key: wireless, State: true})
			expect(true, true)
			send(&api.SwitchCommandRequest{Key: usb, State: false})
			expect(false, true)
			host.wireless.Store(0) // Android can switch wireless debugging off after a network change.
			r.AdbChanged()
			expect(false, false)
		})
	}
}
