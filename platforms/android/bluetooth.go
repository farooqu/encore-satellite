package android

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/farooqu/encore-satellite/core/ble"
)

// Bluetooth is an in-process native scanner, not an unrestricted command/JS
// bridge. Generation tokens fence callbacks crossing JNI during cancellation.
type Bluetooth interface {
	StartScan(generation int64) error
	StopScan(generation int64) error
}

// BluetoothScanner preserves Android's raw legacy ScanRecord bytes. It never
// fabricates address types or GATT handles. Older APIs report explicit unknown
// address types and must only be offered to a non-connectable proxy.
type BluetoothScanner struct {
	host         Bluetooth
	mu           sync.Mutex
	generation   int64
	ctx          context.Context
	found        func(ble.Advertisement)
	failed       chan error
	last         time.Time
	scanActivity time.Time
	state        string
	valid        uint64
	restarts     uint64
	attempts     int // Since the last valid ad, even across scan leases.
}

const bluetoothSilence = 2 * time.Minute

var bluetoothBackoff = [...]time.Duration{15 * time.Second, time.Minute}

type BluetoothDiagnostics struct {
	State    string
	Last     time.Time
	Valid    uint64
	Restarts uint64
}

func NewBluetoothScanner(host Bluetooth) *BluetoothScanner { return &BluetoothScanner{host: host} }

func (s *BluetoothScanner) Diagnostics() BluetoothDiagnostics {
	s.mu.Lock()
	defer s.mu.Unlock()
	return BluetoothDiagnostics{State: s.state, Last: s.last, Valid: s.valid, Restarts: s.restarts}
}

func (s *BluetoothScanner) Scan(ctx context.Context, _ bool, ready func() error, found func(ble.Advertisement)) error {
	s.mu.Lock()
	if s.failed != nil {
		s.mu.Unlock()
		return errors.New("Android scanner already leased")
	}
	failed := make(chan error, 1)
	s.failed = failed
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.failed, s.ctx = nil, nil
		if ctx.Err() != nil {
			s.state = "idle"
		} else {
			s.state = "failed"
		}
		s.mu.Unlock()
	}()
	for automatic := false; ; automatic = true {
		if err := ctx.Err(); err != nil {
			return err
		}
		backoff, err := s.scan(ctx, automatic, found, failed, ready)
		if err != nil {
			return err
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// Each native registration is fenced and stopped before any backoff or retry.
// Returning a positive delay requests another registration in the same lease.
func (s *BluetoothScanner) scan(ctx context.Context, automatic bool, found func(ble.Advertisement), failed <-chan error, ready func() error) (backoff time.Duration, err error) {
	s.mu.Lock()
	s.generation++
	generation := s.generation
	s.ctx = ctx
	s.found, s.scanActivity, s.state = found, time.Now(), "awaiting_advertisements"
	if automatic {
		s.attempts++
		s.restarts++
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.found = nil
		s.mu.Unlock()
		if stopErr := s.host.StopScan(generation); err == nil && stopErr != nil {
			err = stopErr
		}
	}()
	if err := s.host.StartScan(generation); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := ready(); err != nil {
		return 0, err
	}
	timer := time.NewTimer(bluetoothSilence)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case err := <-failed:
			return 0, err
		case <-timer.C:
			s.mu.Lock()
			// If the native error and deadline become ready together, prefer
			// the explicit error. It follows the existing manual-retry path.
			select {
			case err := <-failed:
				s.mu.Unlock()
				return 0, err
			default:
			}
			remaining := bluetoothSilence - time.Since(s.scanActivity)
			if remaining <= 0 {
				if s.attempts < len(bluetoothBackoff) {
					s.found = nil // A retired callback cannot re-arm the budget.
					s.state = "restart_backoff"
					delay := bluetoothBackoff[s.attempts]
					s.mu.Unlock()
					return delay, nil
				}
				s.state = "quiet"
				remaining = bluetoothSilence
			}
			s.mu.Unlock()
			timer.Reset(remaining)
		}
	}
}

// Report is bounded/nonblocking at the protocol consumer. Holding mu fences the
// final callback against Scan's return; the caller must not retain native data.
func (s *BluetoothScanner) Report(generation int64, address string, addressType, rssi int, data []byte) {
	if (addressType != int(ble.AddressTypeUnknown) && (addressType < 0 || addressType > 1)) || rssi < -127 || rssi > 20 || len(data) == 0 || len(data) > 62 {
		return
	}
	a, err := strconv.ParseUint(strings.ReplaceAll(address, ":", ""), 16, 48)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.found != nil && generation == s.generation && s.ctx.Err() == nil {
		s.last = time.Now()
		s.scanActivity, s.state = s.last, "receiving_advertisements"
		s.valid++
		s.attempts = 0
		s.found(ble.Advertisement{Address: a, AddressType: uint8(addressType), RSSI: int8(rssi), Data: append([]byte(nil), data...)})
	}
}

func (s *BluetoothScanner) Failed(generation int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.found != nil && generation == s.generation {
		select {
		case s.failed <- errors.New("Android BLE scan unavailable"):
		default:
		}
	}
}
