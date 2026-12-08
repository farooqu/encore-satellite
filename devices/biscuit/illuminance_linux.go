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

const biscuitLightDriver = "/sys/bus/i2c/drivers/tsl2540"

type biscuitLight string

func discoverLight(driverDir string) *illuminance.Monitor {
	// The driver directory lists bound devices, independent of I²C bus numbering.
	// Legacy kernels lack als_measurement even if the chip is bound.
	paths, _ := filepath.Glob(filepath.Join(driverDir, "*-0039", "als_measurement"))
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return illuminance.New(biscuitLight(path))
		}
	}
	return nil
}

func (s biscuitLight) Read(ctx context.Context) (illuminance.Reading, error) {
	// Keep the sysfs read off API and audio workers and allow cancellation.
	cmd := exec.CommandContext(ctx, "/bin/cat", string(s))
	cmd.WaitDelay = 100 * time.Millisecond
	b, err := cmd.Output()
	if err != nil {
		return illuminance.Reading{}, err
	}
	fields := strings.Fields(string(b))
	if len(fields) != 7 || fields[0] != "1" {
		return illuminance.Reading{}, fmt.Errorf("invalid light measurement format")
	}
	var values [6]uint64
	for i, bits := range [...]int{64, 63, 63, 16, 16, 16} {
		values[i], err = strconv.ParseUint(fields[i+1], 10, bits)
		if err != nil {
			return illuminance.Reading{}, fmt.Errorf("invalid light measurement: %w", err)
		}
	}
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		return illuminance.Reading{}, err
	}
	start, end := int64(values[1]), int64(values[2])
	age := time.Duration(now.Nano() - start)
	if start == 0 || end < start || end > now.Nano() || age > illuminance.MaxAge {
		return illuminance.Reading{}, fmt.Errorf("invalid or expired light acquisition time")
	}
	// The measurement brackets the bus acquisition, not the optical integration.
	return illuminance.Reading{Lux: float64(values[3]), At: time.Now().Add(-age)}, nil
}
