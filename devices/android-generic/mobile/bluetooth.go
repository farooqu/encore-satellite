package mobile

import (
	"errors"
	"time"

	"github.com/farooqu/encore-satellite/backends/bluetooth"
	"github.com/farooqu/encore-satellite/core/ble"
	androidhost "github.com/farooqu/encore-satellite/platforms/android"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"
)

// Bluetooth is the gomobile-compatible native scanner boundary.
type Bluetooth interface {
	StartScan(generation int64) error
	StopScan(generation int64) error
}

// ConfigureBluetooth runs once, before opening listeners. A nil host leaves
// only the saved switch. PauseBluetooth gates temporary scan availability.
func (r *Runtime) ConfigureBluetooth(host Bluetooth) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil || r.bluetoothConfigured {
		return errors.New("Bluetooth must be configured once before start")
	}
	r.bluetoothConfigured = true
	var scanner ble.Scanner
	if host != nil {
		r.radio = androidhost.NewBluetoothScanner(host)
		scanner = r.radio
	}
	r.proxy = r.newBluetooth(scanner)
	return nil
}

func (r *Runtime) newBluetooth(scanner ble.Scanner) *bluetooth.Proxy {
	b := bluetooth.New(scanner, bluetooth.Options{Enabled: r.config.BluetoothProxy, SaveEnabled: func(enabled bool) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		next := r.config
		next.BluetoothProxy = enabled
		if err := r.save(next); err != nil {
			return err
		}
		r.config = next
		return nil
	}})
	b.SetPaused(true) // No activity/foreground/permission assertion at open.
	return b
}

func (r *Runtime) BluetoothEnabled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.config.BluetoothProxy
}

func (r *Runtime) BluetoothSetupPending() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.config.BluetoothPending
}

// ApproveBluetoothSetup is called by the local Android UI, not by the ESPHome
// switch. It does not change the desired setting or grant scan permission.
func (r *Runtime) ApproveBluetoothSetup() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.config.BluetoothPending {
		return nil
	}
	next := r.config
	next.BluetoothPending = false
	if err := r.save(next); err != nil {
		return err
	}
	r.config = next
	return nil
}

func (r *Runtime) SetBluetoothEnabled(enabled bool) error {
	r.mu.Lock()
	proxy := r.proxy
	r.mu.Unlock()
	return proxy.SetEnabled(enabled)
}

func (r *Runtime) PauseBluetooth(paused bool) {
	r.mu.Lock()
	proxy := r.proxy
	paused = paused || r.config.BluetoothPending
	r.mu.Unlock()
	proxy.SetPaused(paused)
}

func (r *Runtime) BluetoothAdvertisement(generation int64, address string, addressType, rssi int, data []byte) {
	if r.radio != nil {
		r.radio.Report(generation, address, addressType, rssi, data)
	}
}

func (r *Runtime) BluetoothScanFailed(generation int64) {
	if r.radio != nil {
		r.radio.Failed(generation)
	}
}

const bluetoothScannerStateID = "bluetooth_scanner_state"

var bluetoothMetrics = [...]struct{ id, name, unit string }{
	{"bluetooth_last_advertisement_age", "Bluetooth last advertisement age", "s"},
	{"bluetooth_valid_advertisements", "Bluetooth valid advertisements", ""},
	{"bluetooth_automatic_restarts", "Bluetooth automatic restarts", ""},
}

func bluetoothEntityKey(id string) uint32 { return (&esphome.Base{ObjectID: id}).Key() }

func listBluetoothDiagnostics(send func(proto.Message) error) error {
	if err := send(&api.ListEntitiesTextSensorResponse{Key: bluetoothEntityKey(bluetoothScannerStateID), ObjectId: bluetoothScannerStateID,
		Name: "Bluetooth scanner state", EntityCategory: esphome.CategoryDiagnostic}); err != nil {
		return err
	}
	for _, metric := range bluetoothMetrics {
		if err := send(&api.ListEntitiesSensorResponse{Key: bluetoothEntityKey(metric.id), ObjectId: metric.id,
			Name: metric.name, UnitOfMeasurement: metric.unit, EntityCategory: esphome.CategoryDiagnostic}); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) bluetoothDiagnosticStates() []proto.Message {
	d := r.radio.Diagnostics()
	if gate := r.proxy.ScanGate(); gate != "" {
		d.State = gate
	} else if d.State == "" || d.State == "idle" {
		d.State = "starting"
	}
	states := []proto.Message{&api.TextSensorStateResponse{Key: bluetoothEntityKey(bluetoothScannerStateID), State: d.State}}
	var age float32
	if !d.Last.IsZero() {
		age = float32(time.Since(d.Last) / time.Second)
	}
	values := [...]float32{age, float32(d.Valid), float32(d.Restarts)}
	for i, metric := range bluetoothMetrics {
		states = append(states, &api.SensorStateResponse{Key: bluetoothEntityKey(metric.id), State: values[i], MissingState: i == 0 && d.Last.IsZero()})
	}
	return states
}
