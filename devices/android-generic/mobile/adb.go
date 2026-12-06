package mobile

import (
	"errors"
	"sync"

	"github.com/farooqu/encore-satellite/backends/esphome/controls"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"
)

// AdbHost reads and writes Android's real debugging settings. AdbState returns
// 0 for off, 1 for on, and -1 if ownership, policy or support is unavailable.
type AdbHost interface {
	AdbState(wireless bool) int32
	SetAdbEnabled(wireless, enabled bool)
}

type adbControls struct {
	mu            sync.Mutex // Order subscription snapshots and broadcasts.
	host          AdbHost
	usb, wireless bool
	changes       chan struct{}
}

// ConfigureAdb snapshots the native device capabilities before Start. The
// host checks them again for every subsequent state read and policy write.
func (r *Runtime) ConfigureAdb(host AdbHost) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil || r.adb.host != nil {
		return errors.New("ADB must be configured once before startup")
	}
	if host != nil {
		r.adb.host = host
		r.adb.usb = host.AdbState(false) >= 0
		r.adb.wireless = host.AdbState(true) >= 0
		r.adb.changes = make(chan struct{}, 1)
	}
	return nil
}

// AdbChanged schedules a readback without blocking Android's settings observer.
func (r *Runtime) AdbChanged() {
	select {
	case r.adb.changes <- struct{}{}:
	default:
	}
}

func (a *adbControls) bind(bindings controls.Bindings) controls.Bindings {
	bind := func(entity controls.Entity[*api.SwitchCommandRequest], wireless bool) controls.Binding {
		return entity.Bind(func(c *esphome.Conn, m *api.SwitchCommandRequest) error {
			// Android checks ownership again here, even for a formerly listed entity.
			a.host.SetAdbEnabled(wireless, m.State)
			return a.sendStates(c.Send)
		})
	}
	if a.usb && a.host.AdbState(false) >= 0 {
		bindings = append(bindings, bind(controls.USBADB, false))
	}
	if a.wireless && a.host.AdbState(true) >= 0 {
		bindings = append(bindings, bind(controls.WirelessADB, true))
	}
	return bindings
}

func (a *adbControls) sendStates(send func(proto.Message) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.usb {
		state := a.host.AdbState(false)
		if err := send(&api.SwitchStateResponse{Key: controls.USBADB.Key(), State: state == 1, MissingState: state < 0}); err != nil {
			return err
		}
	}
	if a.wireless {
		state := a.host.AdbState(true)
		return send(&api.SwitchStateResponse{Key: controls.WirelessADB.Key(), State: state == 1, MissingState: state < 0})
	}
	return nil
}
