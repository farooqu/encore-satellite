package biscuit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/farooqu/encore-satellite/core/illuminance"
	"golang.org/x/sys/unix"
)

const biscuitLightDrivers = "/sys/bus/i2c/drivers"
const biscuitALSProperty = "/sys/firmware/devicetree/base/idme/alscal/value"

type biscuitALSPoint struct {
	ch0, ch1 uint16
	value    float64
	fields   []string
}

var biscuitALSFields = regexp.MustCompile(`^ams_(0|400)_0=([0-9]{1,5}),([0-9]{1,10}(?:\.[0-9]{1,9})?)(?:,([0-9]{1,5}))?$`)

func readBiscuitALS(root string) (dark, reference biscuitALSPoint, err error) {
	f, err := os.Open(filepath.Join(root, biscuitALSProperty))
	if err != nil {
		return dark, reference, err
	}
	defer f.Close()
	const limit = 1024
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return dark, reference, errors.New("unreadable factory light calibration")
	}
	var seenDark, seenReference bool
	for _, field := range strings.Fields(strings.TrimRight(string(data), "\x00")) {
		key, _, _ := strings.Cut(field, "=")
		var point *biscuitALSPoint
		var seen *bool
		switch key {
		case "ams_0_0":
			point, seen = &dark, &seenDark
		case "ams_400_0":
			point, seen = &reference, &seenReference
		default:
			continue
		}
		if *seen {
			*point = biscuitALSPoint{}
			continue
		}
		*seen = true
		m := biscuitALSFields.FindStringSubmatch(field)
		if m == nil || (m[1] == "0" && m[4] == "") {
			continue
		}
		ch0, err0 := strconv.ParseUint(m[2], 10, 16)
		ch1, err1 := strconv.ParseUint(m[4], 10, 16)
		if err0 != nil || (m[4] != "" && err1 != nil) {
			continue
		}
		value, _ := strconv.ParseFloat(m[3], 64)
		*point = biscuitALSPoint{uint16(ch0), uint16(ch1), value, m}
	}
	return dark, reference, nil
}

type biscuitLight struct {
	path            string
	dark, reference biscuitALSPoint
}

func discoverLight(driversDir, root string) *illuminance.Monitor {
	// Keep the existing TSL2540 source when present. A bound driver alone
	// isn't enough: both sources must expose the fresh measurement ABI.
	for _, pattern := range []string{"tsl2540/*-0039", "tsl258x/*-0029"} {
		paths, _ := filepath.Glob(filepath.Join(driversDir, pattern, "als_measurement"))
		for _, path := range paths {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				dark, reference, _ := readBiscuitALS(root)
				return illuminance.New(biscuitLight{path, dark, reference})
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
	cmd := exec.CommandContext(ctx, "/bin/cat", s.path)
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
	case "3": // TSL2584TSV: gain × integration cycles and raw channels.
		luxBits, luxDivisor = 16, 1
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
	lux := float64(values[3]) / luxDivisor
	calibrated := s.dark.fields != nil && s.reference.value >= 1 && s.reference.ch0 > s.dark.ch0
	switch fields[0] {
	case "1":
		// Only the TSL2540 ABI subtracts its dark offsets and uses whole lux.
		if calibrated && strings.HasSuffix(filepath.Base(filepath.Dir(s.path)), "-0039") {
			lux = 400 * lux / s.reference.value
		}
	case "3":
		gainCycles, ch0, ch1 := values[3], int(values[4]), int(values[5])
		if gainCycles == 0 || gainCycles > 111*255 {
			return biscuitLightMeasurement{}, fmt.Errorf("invalid light integration settings")
		}
		lux = 0
		if ch0+ch1 > 6 { // Vendor noise floor, applied to raw counts.
			if calibrated {
				ch0 -= int(s.dark.ch0)
				ch1 -= int(s.dark.ch1)
			}
			// Vendor estimate: integration cycles are 2.7 ms. Keep full
			// precision before comparing against the millilux reference.
			millilux := float64(max(0, 1000*ch0-1190*ch1)) * 105 / (2.7 * float64(gainCycles))
			if calibrated {
				lux = 400 * millilux / s.reference.value
			} else {
				lux = float64(uint64(millilux)) / 1000
			}
		}
	}
	// Use the driver's acquisition interval, not the Go poll time.
	return biscuitLightMeasurement{
		reading: illuminance.Reading{Lux: lux, At: time.Now().Add(-age)},
		seq:     values[0], start: values[1], end: values[2], channel0: values[4], channel1: values[5],
	}, nil
}
