package android_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/farooqu/encore-satellite/core/ble"
	androidhost "github.com/farooqu/encore-satellite/platforms/android"
)

type nativeScan struct {
	started, stopped chan int64
	startError       error
	stopError        error
}

func (n nativeScan) StartScan(g int64) error { n.started <- g; return n.startError }
func (n nativeScan) StopScan(g int64) error  { n.stopped <- g; return n.stopError }

func TestNativeScanPreservesBytesAndFencesCancelledGenerations(t *testing.T) {
	n := nativeScan{started: make(chan int64, 2), stopped: make(chan int64, 2)}
	s := androidhost.NewBluetoothScanner(n)
	ads := make(chan ble.Advertisement, 8)
	for run := 0; run < 2; run++ {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		done := make(chan error, 1)
		go func() { done <- s.Scan(ctx, true, func() error { return nil }, func(a ble.Advertisement) { ads <- a }) }()
		var token int64
		select {
		case token = <-n.started:
		case <-ctx.Done():
			t.Fatal("scan did not start")
		}
		data := []byte{2, 1, 6, 3, 0xff, 0x12, 0x9a}
		s.Report(token-1, "C0:FE:19:82:E3:45", 1, -73, data)
		s.Report(token, "C0:FE:19:82:E3:45", 2, -73, data)
		s.Report(token, "C0:FE:19:82:E3:45", 1, -73, make([]byte, 63))
		s.Report(token, "C0:FE:19:82:E3:45", 1, -73, data)
		data[6] = 0
		select {
		case a := <-ads:
			if a.Address != 0xc0fe1982e345 || a.AddressType != 1 || a.RSSI != -73 || !reflect.DeepEqual(a.Data, []byte{2, 1, 6, 3, 0xff, 0x12, 0x9a}) {
				t.Fatalf("corrupted advertisement: %+v", a)
			}
		case <-ctx.Done():
			t.Fatal("missing advertisement")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("cancellation hung")
		}
		if stopped := <-n.stopped; stopped != token {
			t.Fatal("wrong generation stopped")
		}
		s.Report(token, "C0:FE:19:82:E3:45", 1, -73, data)
		select {
		case extra := <-ads:
			t.Fatalf("late/invalid callback delivered: %+v", extra)
		default:
		}
	}
}

func TestNativeStartFailureStillCleansUpRegistration(t *testing.T) {
	denied := errors.New("permission revoked during start")
	n := nativeScan{started: make(chan int64, 1), stopped: make(chan int64, 1), startError: denied}
	s := androidhost.NewBluetoothScanner(n)
	err := s.Scan(context.Background(), true, func() error {
		t.Fatal("reported running after native start failed")
		return nil
	}, func(ble.Advertisement) { t.Fatal("delivered after failed start") })
	if !errors.Is(err, denied) {
		t.Fatalf("lost native failure: %v", err)
	}
	select {
	case token := <-n.stopped:
		if token != <-n.started {
			t.Fatal("cleaned up another generation")
		}
	default:
		t.Fatal("partial native registration was not cleaned up")
	}
}

func TestBluetoothWatchdogStopsRestartingUntilValidTraffic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := nativeScan{started: make(chan int64, 8), stopped: make(chan int64, 8)}
		s := androidhost.NewBluetoothScanner(n)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		var delivered int
		go func() {
			done <- s.Scan(ctx, true, func() error { return nil }, func(ble.Advertisement) { delivered++ })
		}()
		current := <-n.started
		d := s.Diagnostics()
		if !d.Last.IsZero() || d.Valid != 0 || d.Restarts != 0 {
			t.Fatalf("initial diagnostics: %+v", d)
		}
		advance := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
		for i, delay := range []time.Duration{15 * time.Second, time.Minute} {
			advance(2 * time.Minute)
			if len(n.stopped) != 1 || <-n.stopped != current || s.Diagnostics().State != "restart_backoff" {
				t.Fatal("silent registration did not stop before backoff")
			}
			s.Report(current, "C0:FE:19:82:E3:45", 255, -73, []byte{2, 1, 6})
			advance(delay - time.Second)
			if len(n.started) != 0 {
				t.Fatal("restart ignored backoff")
			}
			advance(time.Second)
			if len(n.started) != 1 || s.Diagnostics().Restarts != uint64(i+1) {
				t.Fatalf("expected automatic attempt %d", i+1)
			}
			if next := <-n.started; next <= current {
				t.Fatal("restart reused generation")
			} else {
				current = next
			}
		}
		s.Report(current, "not a MAC", 255, -73, []byte{2, 1, 6})
		advance(time.Hour)
		if d := s.Diagnostics(); d.State != "quiet" || d.Valid != 0 || !d.Last.IsZero() || len(n.stopped) != 0 || len(n.started) != 0 {
			t.Fatalf("quiet scanner restarted or counted rejected packets: %+v", d)
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || <-n.stopped != current {
			t.Fatal("quiet scan did not stop on cancellation")
		}
		ctx, cancel = context.WithCancel(t.Context())
		defer cancel()
		go func() {
			done <- s.Scan(ctx, true, func() error { return nil }, func(ble.Advertisement) { delivered++ })
		}()
		current = <-n.started
		advance(time.Hour)
		if d := s.Diagnostics(); d.Restarts != 2 || d.State != "quiet" || len(n.started) != 0 {
			t.Fatalf("fresh lease reset the quiet-room budget: %+v", d)
		}
		s.Report(current, "C0:FE:19:82:E3:45", 255, -73, []byte{2, 1, 6})
		advance(119 * time.Second)
		s.Report(current, "C0:FE:19:82:E3:45", 255, -73, []byte{2, 1, 6})
		advance(119 * time.Second)
		if d := s.Diagnostics(); d.State != "receiving_advertisements" || d.Valid != 2 || time.Since(d.Last) != 119*time.Second || delivered != 2 || len(n.stopped) != 0 {
			t.Fatalf("valid traffic did not postpone the restart: %+v (delivered %d)", d, delivered)
		}
		advance(16 * time.Second)
		if len(n.started) != 1 || s.Diagnostics().Restarts != 3 {
			t.Fatal("valid traffic did not re-arm recovery")
		}
		cancel()
		<-done
	})
}

func TestBluetoothWatchdogCancelsPendingRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := nativeScan{started: make(chan int64, 2), stopped: make(chan int64, 2)}
		s := androidhost.NewBluetoothScanner(n)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- s.Scan(ctx, true, func() error { return nil }, func(ble.Advertisement) {}) }()
		if first, stopped := <-n.started, <-n.stopped; first != stopped {
			t.Fatal("wrong registration stopped")
		}
		if err := s.Scan(t.Context(), true, func() error { return nil }, func(ble.Advertisement) {}); err == nil {
			t.Fatal("second lease entered during backoff")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("wrong cancellation result: %v", err)
		}
		time.Sleep(time.Minute)
		if d := s.Diagnostics(); len(n.started) != 0 || d.Restarts != 0 {
			t.Fatalf("cancelled restart went ahead: %+v", d)
		}
	})
}

func TestBluetoothWatchdogDoesNotRestartAfterFailedCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		denied := errors.New("permission revoked during cleanup")
		n := nativeScan{started: make(chan int64, 2), stopped: make(chan int64, 2), stopError: denied}
		s := androidhost.NewBluetoothScanner(n)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		if err := s.Scan(ctx, true, func() error { return nil }, func(ble.Advertisement) {}); !errors.Is(err, denied) {
			t.Fatalf("cleanup failure lost: %v", err)
		}
		if d := s.Diagnostics(); len(n.started) != 1 || len(n.stopped) != 1 || d.Restarts != 0 {
			t.Fatalf("automatic restart attempted over failed cleanup: %+v", d)
		}
	})
}
