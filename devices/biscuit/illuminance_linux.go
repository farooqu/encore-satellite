package biscuit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/farooqu/encore-satellite/core/illuminance"
	"golang.org/x/sys/unix"
)

const biscuitLightDrivers = "/sys/bus/i2c/drivers"

type biscuitLight string

func discoverLight(driversDir string) *illuminance.Monitor {
	// Keep the existing TSL2540 source when present. A bound driver alone
	// isn't enough: both sources must expose the fresh measurement ABI.
	for _, pattern := range []string{"tsl2540/*-0039", "tsl258x/*-0029"} {
		paths, _ := filepath.Glob(filepath.Join(driversDir, pattern, "als_measurement"))
		for _, path := range paths {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return illuminance.New(biscuitLight(path))
			}
		}
	}
	return nil
}

func (s biscuitLight) Read(ctx context.Context) (illuminance.Reading, error) {
	measurement, err := s.measure(ctx)
	return measurement.reading, err
}

type biscuitLightMeasurement struct {
	reading            illuminance.Reading
	seq, start, end    uint64
	channel0, channel1 uint64
}

func (s biscuitLight) measure(ctx context.Context) (biscuitLightMeasurement, error) {
	// Keep the sysfs read off API and audio workers and allow cancellation.
	cmd := exec.CommandContext(ctx, "/bin/cat", string(s))
	cmd.WaitDelay = 100 * time.Millisecond
	b, err := cmd.Output()
	if err != nil {
		return biscuitLightMeasurement{}, err
	}
	fields := strings.Fields(string(b))
	if len(fields) != 7 {
		return biscuitLightMeasurement{}, fmt.Errorf("invalid light measurement format")
	}
	var luxBits int
	var luxDivisor float64
	switch fields[0] {
	case "1": // TSL2540 and older TSL2584TSV: whole lux.
		luxBits, luxDivisor = 16, 1
	case "2": // TSL2584TSV: millilux.
		luxBits, luxDivisor = 32, 1000
	default:
		return biscuitLightMeasurement{}, fmt.Errorf("invalid light measurement format")
	}
	var values [6]uint64
	for i, bits := range [...]int{64, 63, 63, luxBits, 16, 16} {
		values[i], err = strconv.ParseUint(fields[i+1], 10, bits)
		if err != nil {
			return biscuitLightMeasurement{}, fmt.Errorf("invalid light measurement: %w", err)
		}
	}
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		return biscuitLightMeasurement{}, err
	}
	start, end := int64(values[1]), int64(values[2])
	age := time.Duration(now.Nano() - start)
	if start == 0 || end < start || end > now.Nano() || age > illuminance.MaxAge {
		return biscuitLightMeasurement{}, fmt.Errorf("invalid or expired light acquisition time")
	}
	// Use the driver's acquisition interval, not the Go poll time.
	return biscuitLightMeasurement{
		reading: illuminance.Reading{Lux: float64(values[3]) / luxDivisor, At: time.Now().Add(-age)},
		seq:     values[0], start: values[1], end: values[2], channel0: values[4], channel1: values[5],
	}, nil
}
