package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// Ordinary sources keep two boots; flight also archives two older boots and
// freezes the first network/radio incident in each boot. See flight_linux.go.
const bootLogSegment = 64 << 10

type bootRecord struct {
	text     string
	critical bool
}

type bootLogQueue struct {
	records  chan bootRecord
	dropped  atomic.Uint64
	identity string
}

func newBootLogQueue() *bootLogQueue {
	return &bootLogQueue{records: make(chan bootRecord, 60)}
}

var bootLogSequence atomic.Uint64

func captureBootLog(ctx context.Context, source string) {
	switch source {
	case "app", "wifi", "dhcp", "enrollment", "system":
	default:
		return
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(bytes.TrimSpace(boot)) != 36 {
		return // The shell drains service output if capture cannot start.
	}
	startWriter := func(name string) (*bootLogQueue, func()) {
		records := newBootLogQueue()
		if name == "flight" {
			records.identity = flightIdentity()
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			keepBootLog(records, filepath.Join("/data/encore/diagnostics", name), bytes.TrimSpace(boot), 5*time.Second, func() bool {
				_, err := os.Stat("/run/encore/base-ready")
				return err == nil
			})
		}()
		return records, func() { close(records.records); <-done }
	}
	records, finish := startWriter(source)
	defer finish()
	if source == "system" {
		// Dump traffic can flood the ordinary system queue. Keep milestones
		// in their own bounded history so that noise cannot evict them.
		radio, finishRadio := startWriter("radio")
		defer finishRadio()
		flight, finishFlight := startWriter("flight")
		defer finishFlight()
		probeCtx, stopProbe := context.WithCancel(ctx)
		probeDone := make(chan struct{})
		go func() {
			defer close(probeDone)
			observeFlightHealth(probeCtx, flight)
		}()
		defer func() { stopProbe(); <-probeDone }()
		readSystemLog(ctx, records, radio, flight)
	} else {
		// Only allowlisted summaries enter the flight timeline. Raw service
		// output stays in its existing log, never in the incident snapshots.
		fd, err := unix.Open("/dev/kmsg", unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			defer unix.Close(fd)
		}
		readServiceLog(os.Stdin, os.Stdout, records, func(line string) {
			if event := flightServiceEvent(source, line); event != "" {
				if fd < 0 {
					queueBootLog(records, "recorder event_publish_failed")
				} else if _, err := unix.Write(fd, []byte("<6>encore flight: "+event)); err != nil {
					queueBootLog(records, "recorder event_publish_failed")
				}
			}
		})
	}
}

func bootLogText(line string) string {
	var now unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_BOOTTIME, &now)
	text := fmt.Sprintf("%s uptime_us=%d seq=%d:%d clock=%s %s",
		time.Now().UTC().Format(time.RFC3339Nano), now.Nano()/1000,
		os.Getpid(), bootLogSequence.Add(1), flightClockState(), line)
	if len(text) > 1023 {
		text = text[:1011] + " [truncated]"
	}
	return text + "\n"
}

func queueBootLog(q *bootLogQueue, line string) {
	record := bootRecord{text: bootLogText(line), critical: criticalBootEvent(line)}
	select {
	case q.records <- record:
		return
	default:
	}
	// A stuck disk must not slow the pipe drainer. Keep the newest evidence.
	select {
	case <-q.records:
		q.dropped.Add(1)
	default:
	}
	// Flight has both the kernel reader and a health observer as producers.
	select {
	case q.records <- record:
	default:
		q.dropped.Add(1)
	}
}

func readServiceLog(in io.Reader, live io.Writer, records *bootLogQueue, report func(string)) {
	r := bufio.NewReaderSize(in, 1024)
	remaining, continued := 128<<10, false
	for {
		line, err := r.ReadSlice('\n')
		if n := min(remaining, len(line)); n > 0 {
			_, _ = live.Write(line[:n]) // Preserve the existing bounded RAM log.
			remaining -= n
		}
		if !continued && len(line) != 0 {
			text := string(bytes.TrimRight(line, "\r\n"))
			if err == bufio.ErrBufferFull {
				text += " [truncated]"
			}
			queueBootLog(records, text)
			if report != nil {
				report(text)
			}
		}
		continued = err == bufio.ErrBufferFull
		if err != nil && !continued {
			return
		}
	}
}

func keepBootLog(q *bootLogQueue, dir string, boot []byte, interval time.Duration, ready func() bool) {
	t := time.NewTicker(interval)
	defer t.Stop()
	urgent := time.NewTimer(time.Hour)
	urgent.Stop()
	defer urgent.Stop()
	var urgentC <-chan time.Time
	initialized := false
	var pending []string
	var dropped, failures uint64
	flush := func() {
		if !ready() {
			return // Keep bounded startup evidence until storage is ready.
		}
		if !initialized {
			if err := beginBootLog(dir, boot); err != nil {
				failures++
				return
			}
			if q.identity != "" {
				if err := writeBootFile(filepath.Join(dir, "current"), "identity", []byte(q.identity)); err != nil {
					failures++
					return
				}
			}
			initialized = true
		}
		dropped += q.dropped.Swap(0)
		batch := strings.Join(pending, "")
		if dropped != 0 || failures != 0 {
			batch += bootLogText(fmt.Sprintf("recorder loss dropped=%d persistence_failures=%d", dropped, failures))
		}
		if batch == "" {
			return
		}
		current := filepath.Join(dir, "current")
		if err := appendBootLog(current, batch); err != nil {
			failures++ // Retry; a failed fsync can produce duplicate sequence IDs.
			return
		}
		if filepath.Base(dir) == "flight" {
			if err := freezeFlightIncident(current, batch); err != nil {
				failures++
				return
			}
		}
		pending, dropped, failures = nil, 0, 0
	}
	for {
		select {
		case record, ok := <-q.records:
			if !ok {
				flush()
				return
			}
			if len(pending) == cap(q.records) {
				pending = pending[1:]
				dropped++
			}
			pending = append(pending, record.text)
			if record.critical && urgentC == nil {
				urgent.Reset(100 * time.Millisecond) // Coalesce bursts, never fsync in the producer.
				urgentC = urgent.C
			}
		case <-urgentC:
			urgentC = nil
			flush()
		case <-t.C:
			flush()
		}
	}
}

func beginBootLog(dir string, boot []byte) error {
	current := filepath.Join(dir, "current")
	previous := filepath.Join(dir, "previous")
	id := filepath.Join(current, "boot-id")
	if old, err := os.ReadFile(id); err == nil && bytes.Equal(old, boot) {
		if err := writeBootFile(current, "boot-id", boot); err != nil {
			return err
		}
		return syncBootHierarchy(current)
	}
	if _, err := os.Lstat(current); err == nil {
		// Don't evict useful evidence for an interrupted, empty initialization.
		_, active := os.Stat(filepath.Join(current, "log"))
		_, rotated := os.Stat(filepath.Join(current, "log.1"))
		if active == nil || rotated == nil {
			if filepath.Base(dir) == "flight" {
				if err := archiveFlightBoot(dir); err != nil {
					return err
				}
			}
			if err = os.RemoveAll(previous); err != nil {
				return err
			}
			if err = os.Rename(current, previous); err != nil {
				return err
			}
			if err = syncBootDir(dir); err != nil {
				return err
			}
		} else if err = os.RemoveAll(current); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(current, 0o700); err != nil {
		return err
	}
	if err := writeBootFile(current, "boot-id", boot); err != nil {
		return err
	}
	return syncBootHierarchy(current)
}

func syncBootHierarchy(current string) error {
	dir := filepath.Dir(current)
	for _, path := range []string{current, dir, filepath.Dir(dir), filepath.Dir(filepath.Dir(dir))} {
		if err := syncBootDir(path); err != nil {
			return err
		}
	}
	return nil
}

func appendBootLog(dir, batch string) error {
	path := filepath.Join(dir, "log")
	info, err := os.Stat(path)
	newFile := errors.Is(err, os.ErrNotExist)
	if err != nil && !newFile {
		return err
	}
	if !newFile && info.Size()+int64(len(batch)) > bootLogSegment {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.WriteString(batch); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	// A previous attempt may have created the file but failed directory sync.
	// Retry that sync even when this append found an existing file.
	for _, name := range []string{dir, filepath.Dir(dir)} {
		d, err := os.Open(name)
		if err != nil {
			return err
		}
		err = d.Sync()
		d.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func keepKernelRecord(line []byte) bool {
	pri, _, _ := bytes.Cut(line, []byte{','})
	p, err := strconv.Atoi(string(pri))
	if err != nil || p < 0 {
		return false
	}
	if p <= 4 {
		return true
	}
	// Keep OTA userspace breadcrumbs and kernel radio info alongside warnings.
	_, message, _ := bytes.Cut(line, []byte{';'})
	return bytes.HasPrefix(message, []byte("encore native-ota: ")) ||
		p == 6 && bytes.HasPrefix(message, []byte("encore radio: "))
}

// Do not attribute a new network observation to a reset left in the ring by
// an earlier collector. /dev/kmsg records carry microseconds since boot.
func recentRadioReset(line []byte, nowMicros int64) bool {
	header, message, _ := bytes.Cut(line, []byte{';'})
	if string(message) != "encore radio: reset_result=0" {
		return false
	}
	fields := bytes.SplitN(header, []byte{','}, 4)
	if len(fields) != 4 || string(fields[0]) != "6" {
		return false
	}
	stamp, err := strconv.ParseInt(string(fields[2]), 10, 64)
	return err == nil && stamp >= 0 && stamp <= nowMicros && nowMicros-stamp < 5_000_000
}

func radioWiFiObservation(ctx context.Context) (observation, wpaState string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	status, err := exec.CommandContext(ctx, "wpa_cli", "-i", "wlan0", "status").Output()
	_, state, ok := strings.Cut("\n"+string(status), "\nwpa_state=")
	if err != nil || !ok {
		return "wifi_status_unavailable", "unavailable"
	}
	state, _, _ = strings.Cut(state, "\n")
	switch state {
	case "COMPLETED":
	case "DISCONNECTED", "INTERFACE_DISABLED", "INACTIVE", "SCANNING", "AUTHENTICATING", "ASSOCIATING", "ASSOCIATED", "4WAY_HANDSHAKE", "GROUP_HANDSHAKE":
		return "wifi_not_associated", state
	default:
		return "wifi_not_associated", "unknown"
	}
	routes, err := exec.CommandContext(ctx, "ip", "-4", "route", "show", "default", "dev", "wlan0").Output()
	fields := strings.Fields(string(routes))
	if err != nil || len(fields) < 3 || fields[0] != "default" || fields[1] != "via" {
		return "wifi_associated_no_ipv4_gateway", state
	}
	gateway, err := netip.ParseAddr(fields[2])
	if err != nil || !gateway.Is4() || !gateway.IsGlobalUnicast() {
		return "wifi_associated_no_ipv4_gateway", state
	}
	// One local probe, bound to WLAN. Do not log addresses or command output.
	if err := exec.CommandContext(ctx, "ping", "-I", "wlan0", "-c", "1", "-W", "1", gateway.String()).Run(); err != nil {
		return "wifi_associated_gateway_unconfirmed", state
	}
	return "wifi_associated_gateway_reachable", state
}

func postResetWiFiObservation(ctx context.Context, ifindexPath string) (observation, detail string) {
	before, err := os.ReadFile(ifindexPath)
	if errors.Is(err, os.ErrNotExist) {
		return "interface_missing", ""
	}
	index, parseErr := strconv.Atoi(strings.TrimSpace(string(before)))
	if err != nil || parseErr != nil || index <= 0 {
		return "ifindex_unavailable", ""
	}
	observation, state := radioWiFiObservation(ctx)
	after, err := os.ReadFile(ifindexPath)
	if err != nil || !bytes.Equal(before, after) {
		return "interface_changed", ""
	}
	return observation, fmt.Sprintf(" ifindex=%d wpa_state=%s", index, state)
}

func readSystemLog(ctx context.Context, records, radio, flight *bootLogQueue) {
	fd, err := unix.Open("/dev/kmsg", unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err == nil {
		defer unix.Close(fd)
	} else {
		queueBootLog(flight, "recorder kernel_log_unavailable")
	}
	var buf [8192]byte
	seen := make(map[string]string)
	var probeUntil, nextProbe time.Time
	var lastObservation string
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		if fd >= 0 {
			for range 256 {
				n, err := unix.Read(fd, buf[:])
				if err == unix.EPIPE { // Kernel ring wrapped; continue from the oldest surviving message.
					queueBootLog(flight, "recorder kernel_ring_overrun")
					continue
				}
				if err != nil || n == 0 {
					break
				}
				line, _, _ := bytes.Cut(buf[:n], []byte{'\n'})
				_, message, _ := bytes.Cut(line, []byte{';'})
				if event := flightKernelEvent(line); event != "" {
					queueBootLog(flight, event)
				}
				if bytes.HasPrefix(line, []byte("6,")) && bytes.HasPrefix(message, []byte("encore radio: ")) {
					queueBootLog(radio, "kernel "+string(line[:min(len(line), 1000)]))
					switch string(message) {
					case "encore radio: firmware_dump_start":
						probeUntil = time.Time{} // End any earlier reset's observation window.
					case "encore radio: reset_result=0":
						var now unix.Timespec
						if unix.ClockGettime(unix.CLOCK_MONOTONIC, &now) == nil && recentRadioReset(line, now.Nano()/1000) {
							nextProbe = time.Now()
							probeUntil = nextProbe.Add(time.Minute)
							lastObservation = ""
						}
					}
				} else if keepKernelRecord(line) {
					queueBootLog(records, "kernel "+string(line[:min(len(line), 1000)]))
				}
			}
		}
		if now := time.Now(); !probeUntil.IsZero() && !now.Before(nextProbe) {
			if !now.Before(probeUntil) {
				queueBootLog(radio, "encore radio: post_reset_gateway_not_verified")
				probeUntil = time.Time{}
			} else {
				observation, detail := postResetWiFiObservation(ctx, "/sys/class/net/wlan0/ifindex")
				if observation+detail != lastObservation {
					lastObservation = observation + detail
					queueBootLog(radio, "encore radio: post_reset "+lastObservation)
					queueBootLog(flight, "radio post_reset "+lastObservation)
				}
				if observation == "wifi_associated_gateway_reachable" {
					probeUntil = time.Time{}
				}
				nextProbe = now.Add(5 * time.Second)
			}
		}
		for _, service := range [...]string{"base", "radio", "wifi", "dhcp", "bluetooth", "network", "app", "enrollment", "health"} {
			if raw, err := os.ReadFile(filepath.Join("/run/encore/services", service, "exit-status")); err == nil {
				if status, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && (status != 0 || service == "app" || service == "wifi" || service == "dhcp") {
					message := fmt.Sprintf("%s exited status=%d", service, status)
					if message != seen[service] {
						seen[service] = message
						queueBootLog(records, message)
						queueBootLog(flight, message)
					}
				}
			}
		}
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}
