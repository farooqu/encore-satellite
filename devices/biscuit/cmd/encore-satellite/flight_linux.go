package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// The timeline is deliberately an allowlist, not verbose WPA/packet logging.
var flightEventPattern = regexp.MustCompile(`^(wifi_(associated|disconnected|key_negotiated|rekey_failed|auth_rejected|association_rejected)( reason=[0-9]{1,5})?( local=[01])?|wifi_rebind_failed|dhcp_(bound|renew|deconfig|nak|leasefail|lease_lost|renew_requested|lease_acquired|bind_failed)( lease_s=[0-9]{1,10})?|app_connected=(true|false))$`)
var flightReasonPattern = regexp.MustCompile(`(?:^| )reason=([0-9]{1,5})(?: |$)`)
var flightLeasePattern = regexp.MustCompile(`(?:lease time |lease_s=)([0-9]{1,10})(?: |$)`)
var flightRecoveryPattern = regexp.MustCompile(`^service_recovery id=[0-9]{1,10} step=(stp_transport_loss|bluetooth_release|wlan_reassociate|workers_stop|bluetooth_start|dhcp_acquire|app_start|cooldown|local_services) result=(started|ok|timed_out|blocked) elapsed_s=[0-9]{1,10}$`)

func flightServiceEvent(source, line string) string {
	switch source {
	case "wifi":
		if strings.TrimPrefix(line, "wlan0: ") == "Failed to initialize the driver after interface was added" {
			return "wifi_rebind_failed"
		}
		for _, event := range []struct{ marker, name string }{
			{"CTRL-EVENT-DISCONNECTED", "wifi_disconnected"},
			{"CTRL-EVENT-CONNECTED", "wifi_associated"},
			{"Key negotiation completed", "wifi_key_negotiated"},
			{"Group rekeying completed", "wifi_key_negotiated"},
			{"Group Key Handshake failed", "wifi_rekey_failed"},
			{"CTRL-EVENT-AUTH-REJECT", "wifi_auth_rejected"},
			{"CTRL-EVENT-ASSOC-REJECT", "wifi_association_rejected"},
		} {
			if strings.Contains(line, event.marker) {
				result := event.name
				if m := flightReasonPattern.FindStringSubmatch(line); m != nil {
					result += " reason=" + m[1]
				}
				for _, value := range []string{"0", "1"} {
					if strings.Contains(line+" ", "locally_generated="+value+" ") {
						result += " local=" + value
					}
				}
				return result
			}
		}
	case "dhcp":
		for _, event := range []struct{ marker, name string }{
			{"can't bind to interface", "dhcp_bind_failed"},
			{"lease lost, entering init state", "dhcp_lease_lost"},
			{"sending renew", "dhcp_renew_requested"},
			{"lease of ", "dhcp_lease_acquired"},
			{"encore dhcp: event=bound", "dhcp_bound"},
			{"encore dhcp: event=renew", "dhcp_renew"},
			{"encore dhcp: event=deconfig", "dhcp_deconfig"},
			{"encore dhcp: event=nak", "dhcp_nak"},
			{"encore dhcp: event=leasefail", "dhcp_leasefail"},
		} {
			if strings.Contains(line, event.marker) {
				result := event.name
				if m := flightLeasePattern.FindStringSubmatch(line); m != nil {
					result += " lease_s=" + m[1]
				}
				return result
			}
		}
	case "app":
		for _, value := range []string{"true", "false"} {
			if strings.HasSuffix(line, "encore flight: app_connected="+value) {
				return "app_connected=" + value
			}
		}
	}
	return ""
}

func flightKernelEvent(line []byte) string {
	header, message, ok := bytes.Cut(line, []byte{';'})
	fields := strings.Split(string(header), ",")
	if !ok || len(fields) != 4 {
		return ""
	}
	for _, field := range fields[1:3] {
		if _, err := strconv.ParseUint(field, 10, 64); err != nil {
			return ""
		}
	}
	text := string(message)
	event := ""
	if fields[0] == "14" && strings.HasPrefix(text, "encore flight: ") {
		candidate := strings.TrimPrefix(text, "encore flight: ")
		if flightEventPattern.MatchString(candidate) || flightRecoveryPattern.MatchString(candidate) {
			event = candidate
		}
	} else if fields[0] == "6" && strings.HasPrefix(text, "encore radio: ") {
		candidate := strings.TrimPrefix(text, "encore radio: ")
		// Preserve attribution and return codes, but hash firmware-provided
		// signature text rather than copying arbitrary text into this stream.
		if strings.HasPrefix(candidate, "assert_signature=") {
			event = fmt.Sprintf("radio assert_signature_sha256=%x", sha256.Sum256([]byte(strings.TrimPrefix(candidate, "assert_signature="))))
		} else if radioFlightPattern.MatchString(candidate) {
			event = "radio " + candidate
		}
	} else if priority, err := strconv.Atoi(fields[0]); err == nil && priority >= 0 && priority <= 7 {
		switch {
		case strings.Contains(text, "[CONNSYS]core dump start"):
			event = "radio firmware_dump_start legacy=1"
		case strings.HasPrefix(text, "Internal error:"), strings.HasPrefix(text, "Unable to handle kernel"), strings.HasPrefix(text, "Kernel panic"):
			event = "kernel_fault"
		}
	}
	if event == "" {
		return ""
	}
	return "kmsg_seq=" + fields[1] + " kmsg_us=" + fields[2] + " " + event
}

var radioFlightPattern = regexp.MustCompile(`^(firmware_dump_start|reset_start|reset_disabled|reset_result=-?[0-9]+|paged_(dump|trace)_result=-?[0-9]+|diagnostics_skipped queue_pressure|host_assert_state (unavailable|enabled=0|enabled=[0-9]+ driver=[0-9]+ reason=[0-9]+)|` +
	`wlan_reset_begin ifindex=[0-9]+|wlan_reset_end success=[01] queued=[01]|wlan_restart powered=[01]|wlan_func_on success=[01]|wlan_probe_start|wlan_probe_blocked stp_not_ready|wlan_probe_result=-?[0-9]+)$`)

func flightIncident(text string) string {
	if strings.Contains(text, "firmware_dump_start") || strings.Contains(text, "kernel_fault") {
		return "radio"
	}
	for _, marker := range []string{"wifi_disconnected", "wifi_rebind_failed", "dhcp_bind_failed", "dhcp_leasefail", "dhcp_lease_lost", "dhcp_nak", "dhcp exited", "wifi exited", "app_connected=false", "network_health_lost"} {
		if strings.Contains(text, marker) {
			return "network"
		}
	}
	return ""
}

func criticalBootEvent(text string) bool {
	return flightIncident(text) != "" || strings.Contains(text, "encore radio:") ||
		strings.Contains(text, " radio ") || strings.HasPrefix(text, "recorder ") ||
		strings.Contains(text, " service_recovery id=") ||
		strings.Contains(text, "reset_result=") || strings.Contains(text, "exited status=") ||
		strings.Contains(text, "CTRL-EVENT-DISCONNECTED") || strings.Contains(text, "can't bind to interface")
}

func flightClockState() string {
	var tx unix.Timex
	state, err := unix.Adjtimex(&tx)
	if err != nil {
		return "unknown"
	}
	if state == unix.TIME_ERROR || tx.Status&unix.STA_UNSYNC != 0 {
		return "unsynchronized"
	}
	return "synchronized"
}

func flightIdentity() string {
	var result strings.Builder
	kernel, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err == nil {
		fmt.Fprintf(&result, "kernel=%q\n", strings.TrimSpace(string(kernel)))
	}
	for _, file := range []struct{ name, path string }{
		{"build_manifest", "/run/encore/arm64-installed.json"},
		{"wifi_firmware", "/etc/firmware/WIFI_RAM_CODE_8163"},
		{"wmt_config", "/etc/firmware/WMT_SOC.cfg"},
	} {
		data, err := os.ReadFile(file.path)
		if err != nil {
			fmt.Fprintf(&result, "%s=unavailable\n", file.name)
		} else {
			fmt.Fprintf(&result, "%s_sha256=%x\n", file.name, sha256.Sum256(data))
		}
	}
	return result.String()
}

func observeFlightHealth(ctx context.Context, q *bootLogQueue) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	last := ""
	for {
		observation, _ := radioWiFiObservation(ctx)
		if last == "wifi_associated_gateway_reachable" && observation != last {
			queueBootLog(q, "network_health_lost result="+observation)
		}
		queueBootLog(q, "health "+observation+" dhcp="+flightProcessState("/run/udhcpc.pid"))
		last = observation
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func flightProcessState(pidfile string) string {
	data, err := os.ReadFile(pidfile)
	if err != nil {
		return "unknown"
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return "unknown"
	}
	name, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return "absent"
	}
	if strings.TrimSpace(string(name)) != "udhcpc" {
		return "pid_reused"
	}
	return "present" // Presence is not proof of a valid or renewed lease.
}

func syncBootDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// A reader sees either the previous complete file or the new complete file.
// Sync the containing directory before treating the rename as durable.
func writeBootFile(dir, name string, data []byte) error {
	tmp := filepath.Join(dir, "."+name+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncBootDir(dir)
}

func freezeFlightIncident(current, batch string) error {
	for _, kind := range []string{"radio", "network"} {
		matched := false
		for _, line := range strings.Split(batch, "\n") {
			matched = matched || flightIncident(line) == kind
		}
		if !matched {
			continue
		}
		name := "incident-" + kind
		if _, err := os.Stat(filepath.Join(current, name)); err == nil {
			if err := syncBootDir(current); err != nil {
				return err // Retry a rename whose directory sync failed earlier.
			}
			continue // Freeze first evidence; later dump storms cannot evict it.
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		var snapshot []byte
		for _, file := range []string{"log.1", "log"} {
			data, err := os.ReadFile(filepath.Join(current, file))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			snapshot = append(snapshot, data...)
		}
		if err := writeBootFile(current, name, snapshot); err != nil {
			return err
		}
	}
	return nil
}

// Archive previous BEFORE beginBootLog removes it. Numeric generations are
// independent of wall-clock jumps. Interrupted staging is retried, completed
// copies are deduplicated by boot ID, and eviction follows a durable rename.
func archiveFlightBoot(dir string) error {
	previous := filepath.Join(dir, "previous")
	boot, err := os.ReadFile(filepath.Join(previous, "boot-id"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	history := filepath.Join(dir, "history")
	if err := os.MkdirAll(history, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(history)
	if err != nil {
		return err
	}
	var names []string
	var generation uint64
	found := false
	for _, entry := range entries {
		n, err := strconv.ParseUint(entry.Name(), 10, 64)
		if err != nil || !entry.IsDir() {
			continue
		}
		names = append(names, entry.Name())
		generation = max(generation, n)
		id, err := os.ReadFile(filepath.Join(history, entry.Name(), "boot-id"))
		found = found || err == nil && bytes.Equal(id, boot)
	}
	if !found {
		staging := filepath.Join(history, ".pending")
		if err := os.RemoveAll(staging); err != nil {
			return err
		}
		if err := os.Mkdir(staging, 0o700); err != nil {
			return err
		}
		for _, file := range []string{"boot-id", "identity", "log", "log.1", "incident-radio", "incident-network"} {
			data, err := os.ReadFile(filepath.Join(previous, file))
			if errors.Is(err, os.ErrNotExist) && file != "boot-id" {
				continue
			}
			if err != nil {
				return err
			}
			if err := writeBootFile(staging, file, data); err != nil {
				return err
			}
		}
		name := fmt.Sprintf("%020d", generation+1)
		if err := os.Rename(staging, filepath.Join(history, name)); err != nil {
			return err
		}
		names = append(names, name)
	}
	if err := syncBootDir(history); err != nil {
		return err
	}
	if err := syncBootDir(dir); err != nil {
		return err
	}
	sort.Strings(names)
	for len(names) > 2 {
		if err := os.RemoveAll(filepath.Join(history, names[0])); err != nil {
			return err
		}
		names = names[1:]
	}
	return syncBootDir(history)
}
