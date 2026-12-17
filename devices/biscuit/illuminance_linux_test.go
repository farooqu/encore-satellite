package biscuit

import (
	"context"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/farooqu/encore-satellite/backends/bluetooth"
	"github.com/farooqu/encore-satellite/core/illuminance"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"golang.org/x/sys/unix"
)

func TestBiscuitIlluminanceEncryptedAPI(t *testing.T) {
	drivers := t.TempDir()
	factory := filepath.Join(drivers, biscuitALSProperty)
	if err := os.MkdirAll(filepath.Dir(factory), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(factory, []byte("ams_0_0=3,0.000,7 ams_400_0=20,210.000,8\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	chip := filepath.Join(drivers, "tsl258x", "3-0029")
	if err := os.MkdirAll(chip, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(attr, value string) {
		t.Helper()
		tmp := filepath.Join(chip, "next")
		if err := os.WriteFile(tmp, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(chip, attr)); err != nil {
			t.Fatal(err)
		}
	}
	write("illuminance0_input", "999\n")
	if discoverLight(drivers, drivers).Supported() {
		t.Fatal("legacy kernel advertised illuminance")
	}
	const attr = "als_measurement"
	write(attr, "invalid\n")
	d := &biscuitControls{Proxy: bluetooth.New(managementRadio{}, bluetooth.Options{}), light: discoverLight(drivers, drivers)}
	key, err := esphome.GeneratePSK()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- d.Serve(ctx, l, esphome.Info{Name: "light-test"}, key) }()
	t.Cleanup(func() { cancel(); l.Close(); <-done })
	peer := newManagementPeer(t, l.Addr().String(), key)
	peer.send(&api.ListEntitiesRequest{})
	var sensorKey uint32
listing:
	for {
		switch v := peer.receive().(type) {
		case *api.ListEntitiesSensorResponse:
			if sensorKey != 0 || v.ObjectId != "illuminance" || v.UnitOfMeasurement != "lx" || v.AccuracyDecimals != 3 || v.DeviceClass != "illuminance" || v.StateClass != api.SensorStateClass_STATE_CLASS_MEASUREMENT {
				t.Fatalf("unexpected sensor: %v", v)
			}
			sensorKey = v.Key
		case *api.ListEntitiesDoneResponse:
			break listing
		}
	}
	if sensorKey == 0 {
		t.Fatal("missing illuminance entity")
	}
	wantState := func(lux float32, missing bool) {
		t.Helper()
		for {
			if state, ok := peer.receive().(*api.SensorStateResponse); ok && state.Key == sensorKey && state.MissingState == missing {
				if state.State != lux {
					t.Fatalf("got %v lux, want %v", state.State, lux)
				}
				return
			}
		}
	}
	peer.send(&api.SubscribeStatesRequest{})
	wantState(0, true)
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		t.Fatal(err)
	}
	// After dark offsets, (20 - 1.19*10) at gain × cycles 1000
	// produces 315 millilux; 315 at the 210 reference gives 600 lx.
	write(attr, fmt.Sprintf("3 17 %d %d 1000 23 17\n", now.Nano()-100, now.Nano()))
	// The peer read timeout equals the poll interval; give the poll a head start.
	time.Sleep(time.Second)
	wantState(600, false)
	if err := os.Remove(filepath.Join(chip, attr)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	wantState(0, true)
}

func TestBiscuitLightPrefersTSL2540(t *testing.T) {
	drivers := t.TempDir()
	factory := filepath.Join(drivers, biscuitALSProperty)
	if err := os.MkdirAll(filepath.Dir(factory), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(factory, []byte("ams_0_0=3,0,7 ams_400_0=345,298,219\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		t.Fatal(err)
	}
	for device, lux := range map[string]int{"tsl2540/7-0039": 53, "tsl258x/2-0029": 17} {
		dir := filepath.Join(drivers, device)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "als_measurement"), fmt.Appendf(nil, "1 1 %d %d %d 121 8\n", now.Nano()-100, now.Nano(), lux), 0600); err != nil {
			t.Fatal(err)
		}
	}
	light := discoverLight(drivers, drivers)
	if !light.Supported() {
		t.Fatal("no illuminance source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	light.Run(ctx, func() {
		got, err := light.Snapshot()
		if ctx.Err() == nil && (err != nil || math.Abs(got.Lux-71.1409396) > 1e-6) {
			t.Errorf("expected factory-scaled TSL2540 reading: got %+v, %v", got, err)
		}
		cancel()
	})
}

func TestBiscuitLightRejectsExpiredAcquisition(t *testing.T) {
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "als_measurement")
	old := now.Nano() - int64(illuminance.MaxAge+time.Second)
	for _, tc := range []struct {
		start, end int64
		valid      bool
	}{
		{now.Nano() - 100, now.Nano(), true},
		{old, now.Nano(), false},
		{now.Nano(), now.Nano() - 100, false},
		{now.Nano(), now.Nano() + int64(time.Minute), false},
	} {
		if err := os.WriteFile(path, fmt.Appendf(nil, "1 0 %d %d 0 40 12\n", tc.start, tc.end), 0600); err != nil {
			t.Fatal(err)
		}
		reading, err := (biscuitLight{path: path}).Read(t.Context())
		if (err == nil) != tc.valid || (tc.valid && reading.Lux != 0) {
			t.Fatalf("acquisition %v: got %+v, %v", tc, reading, err)
		}
	}
}

func TestBiscuitLightRetainsEstimateWithoutFactoryReference(t *testing.T) {
	root := t.TempDir()
	factory := filepath.Join(root, biscuitALSProperty)
	if err := os.MkdirAll(filepath.Dir(factory), 0700); err != nil {
		t.Fatal(err)
	}
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "als_measurement")
	if err := os.WriteFile(path, fmt.Appendf(nil, "3 1 %d %d 28305 17 0\n", now.Nano()-100, now.Nano()), 0600); err != nil {
		t.Fatal(err)
	}
	for _, record := range []string{"", "ams_0_0=3,0,0 ams_400_0=311,0,46", "ams_0_0=3,0,0 ams_400_0=311,352,46 ams_400_0=311,400,46"} {
		if record != "" {
			if err := os.WriteFile(factory, []byte(record), 0600); err != nil {
				t.Fatal(err)
			}
		}
		dark, reference, _ := readBiscuitALS(root)
		reading, err := (biscuitLight{path, dark, reference}).Read(t.Context())
		if err != nil || reading.Lux != 0.023 {
			t.Fatalf("estimated lux with factory record %q: got %+v, %v", record, reading, err)
		}
	}
}

func TestBiscuitLightReportsDimTSL2584TSVReadings(t *testing.T) {
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		t.Fatal(err)
	}
	light := biscuitLight{
		path:      filepath.Join(t.TempDir(), "als_measurement"),
		dark:      biscuitALSPoint{fields: []string{"0", "0", "0"}},
		reference: biscuitALSPoint{ch0: 311, ch1: 46, value: 352},
	}
	for _, tc := range []struct {
		ch0, ch1 int
		wantLux  float64
	}{
		{0, 0, 0},
		{1, 0, 1.5612769},
		{4, 0, 6.2451076},
		{1, 2, 0},
		{19, 2, 25.948408},
	} {
		record := fmt.Appendf(nil, "3 1 %d %d 28305 %d %d\n", now.Nano()-100, now.Nano(), tc.ch0, tc.ch1)
		if err := os.WriteFile(light.path, record, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := light.Read(t.Context())
		if err != nil || math.Abs(got.Lux-tc.wantLux) > 1e-5 {
			t.Errorf("counts %d/%d: got %+v, %v; want %g lx", tc.ch0, tc.ch1, got, err, tc.wantLux)
		}
	}
}
