package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBootLogKeepsDiagnosticInfoWithoutUnrelatedKmsg(t *testing.T) {
	for _, tc := range []struct {
		line string
		keep bool
	}{
		{"4,163,442166,-;kernel warning", true},
		{"14,164,449500,-;encore native-ota: watchdog_armed timeout_s=25 confirmation_budget_s=230", true},
		{"14,165,501000,-;encore native-ota: slot_confirmed", true},
		{"14,166,501050,-;ordinary userspace info", false},
		{"14,167,502001,-;unrelated text referencing encore native-ota: slot_confirmed", false},
		{"6,168,502043,-;ordinary kernel info", false},
		{"6,169,502050,-;encore radio: firmware_dump_start", true},
		{"6,170,502082,-;encore radio: reset_result=0", true},
		{"14,171,502083,-;encore radio: reset_result=0", false},
		{"6,172,502084,-;encore radio: host_assert_state enabled=1 driver=4 reason=37", true},
		{"6,173,502085,-;encore radio: host_assert_state enabled=0", true},
		{"6,174,502086,-;encore radio: assert_signature=assert@radio.c_123", true},
	} {
		if got := keepKernelRecord([]byte(tc.line)); got != tc.keep {
			t.Errorf("retain %q = %v, want %v", tc.line, got, tc.keep)
		}
	}
}

func TestRecentRadioReset(t *testing.T) {
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"6,9,8000001,-;encore radio: reset_result=0", true},
		{"6,9,8000000,-;encore radio: reset_result=0", false},
		{"6,9,13000001,-;encore radio: reset_result=0", false},
		{"6,9,12000000,-;encore radio: reset_result=1", false},
		{"6,9,12000000,-;encore radio: reset_result=2", false},
		{"14,9,12000000,-;encore radio: reset_result=0", false},
	} {
		if got := recentRadioReset([]byte(tc.line), 13_000_000); got != tc.want {
			t.Errorf("recentRadioReset(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestRadioWiFiObservationChecksGatewayNotJustAssociation(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"wpa_cli": `printf 'ssid=private\nwpa_state=%s\n' "$STATE"`,
		"ip":      `printf 'default via %s dev wlan0\n' "$GATEWAY"`,
		"ping":    `test "$*" = '-I wlan0 -c 1 -W 1 192.0.2.43' && test "$RESPONDS" = yes`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	for _, tc := range []struct{ state, gateway, responds, want string }{
		{"DISCONNECTED", "192.0.2.43", "yes", "wifi_not_associated"},
		{"COMPLETED", "not-an-ip", "yes", "wifi_associated_no_ipv4_gateway"},
		{"COMPLETED", "192.0.2.43", "no", "wifi_associated_gateway_unconfirmed"},
		{"COMPLETED", "192.0.2.43", "yes", "wifi_associated_gateway_reachable"},
	} {
		t.Setenv("STATE", tc.state)
		t.Setenv("GATEWAY", tc.gateway)
		t.Setenv("RESPONDS", tc.responds)
		if got, _ := radioWiFiObservation(context.Background()); got != tc.want {
			t.Errorf("observation for %+v = %q", tc, got)
		}
	}
}

func TestPostResetDistinguishesMissingInterfaceFromSupplicantState(t *testing.T) {
	dir := t.TempDir()
	ifindex := filepath.Join(dir, "ifindex")
	t.Setenv("PATH", dir)
	t.Setenv("IFINDEX", ifindex)
	if err := os.WriteFile(filepath.Join(dir, "wpa_cli"), []byte(`#!/bin/sh
test "$STATE" != unavailable || exit 1
if test "$STATE" = changed; then printf '14\n' > "$IFINDEX"; fi
printf 'wpa_state=%s\nssid=private\n' "$STATE"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ index, state, want string }{
		{"", "unavailable", "interface_missing"},
		{"13", "unavailable", "wifi_status_unavailable ifindex=13 wpa_state=unavailable"},
		{"13", "INTERFACE_DISABLED", "wifi_not_associated ifindex=13 wpa_state=INTERFACE_DISABLED"},
		{"14", "SCANNING", "wifi_not_associated ifindex=14 wpa_state=SCANNING"},
		{"13", "changed", "interface_changed"},
		{"13", "private", "wifi_not_associated ifindex=13 wpa_state=unknown"},
	} {
		if tc.index != "" {
			if err := os.WriteFile(ifindex, []byte(tc.index+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("STATE", tc.state)
		observation, detail := postResetWiFiObservation(context.Background(), ifindex)
		if got := observation + detail; got != tc.want {
			t.Errorf("observation for %+v = %q, want %q", tc, got, tc.want)
		}
	}
}

func TestBootLogKeepsLateOutputAcrossBoots(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "app")
	logFile := func(boot, file string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, boot, file))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	run := func(boot, input string) string {
		var live bytes.Buffer
		records := newBootLogQueue()
		readServiceLog(strings.NewReader(input), &live, records, nil)
		close(records.records)
		keepBootLog(records, dir, []byte(boot), time.Millisecond, func() bool { return true })
		return live.String()
	}
	input := strings.Repeat("ordinary output that fills the RAM log\n", 4096) + "late failure before unplug\n"
	if live := run("old boot", input); live != input[:128<<10] {
		t.Fatalf("RAM output did not stop at the usual cap: %d bytes", len(live))
	}
	run("old boot", "more output without reboot\n")
	run("new boot", "subsequent startup\n")
	if id, old := logFile("previous", "boot-id"), logFile("previous", "log"); id != "old boot" ||
		!strings.Contains(old, "late failure before unplug\n") || !strings.Contains(old, "more output without reboot\n") ||
		strings.Contains(old, "subsequent startup") {
		t.Fatalf("wrong previous boot or missing late output: id=%q", id)
	}
	if current := logFile("current", "log"); !strings.Contains(current, "subsequent startup\n") || strings.Contains(current, "late failure") {
		t.Fatalf("boot histories mixed: %q", current)
	}
}

func TestBootLogBoundsHistoryAndKeepsLastNonEmptyBoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "wifi")
	if err := beginBootLog(dir, []byte("old boot")); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"oldest", "older", "latest"} {
		if err := appendBootLog(filepath.Join(dir, "current"), marker+strings.Repeat("x", 40<<10)); err != nil {
			t.Fatal(err)
		}
	}
	for _, boot := range []string{"empty boot", "new boot"} {
		if err := beginBootLog(dir, []byte(boot)); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "previous"))
	if err != nil || len(entries) != 3 {
		t.Fatalf("unexpected previous boot files: %v, %v", entries, err)
	}
	for file, start := range map[string]string{"log.1": "older", "log": "latest"} {
		b, err := os.ReadFile(filepath.Join(dir, "previous", file))
		if err != nil || len(b) > 64<<10 || !bytes.HasPrefix(b, []byte(start)) {
			t.Fatalf("%s did not retain its bounded segment, len=%d, err=%v", file, len(b), err)
		}
	}
}

func waitFlightText(t *testing.T, path, marker string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), marker) {
			return string(data)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("did not persist %q in %s", marker, path)
	return ""
}

func TestFlightTimelineRedactsServiceData(t *testing.T) {
	for _, tc := range []struct{ source, input, event string }{
		{"wifi", "wlan0: CTRL-EVENT-DISCONNECTED bssid=aa:bb:cc:dd:ee:ff reason=4 locally_generated=0", "wifi_disconnected reason=4 local=0"},
		{"wifi", "wlan0: WPA: Group rekeying completed with aa:bb:cc:dd:ee:ff [GTK=CCMP]", "wifi_key_negotiated"},
		{"wifi", "wlan0: CTRL-EVENT-CONNECTED - Connection to aa:bb:cc:dd:ee:ff completed [id=0 id_str=private]", "wifi_associated"},
		{"wifi", "wlan0: Failed to initialize the driver after interface was added", "wifi_rebind_failed"},
		{"dhcp", "udhcpc: lease of 192.0.2.4 obtained from 192.0.2.1, lease time 43200", "dhcp_lease_acquired lease_s=43200"},
		{"dhcp", "encore dhcp: event=renew lease_s=12345", "dhcp_renew lease_s=12345"},
		{"dhcp", "udhcpc: can't bind to interface wlan0: Protocol not available", "dhcp_bind_failed"},
		{"dhcp", "udhcpc: lease lost, entering init state", "dhcp_lease_lost"},
		{"app", "2026/12/02 12:00:00 encore flight: app_connected=false", "app_connected=false"},
		{"wifi", "psk=private-password", ""},
		{"app", "user supplied transcript with private content", ""},
	} {
		t.Run(tc.event+tc.source, func(t *testing.T) {
			q := newBootLogQueue()
			var events []string
			readServiceLog(strings.NewReader(tc.input+"\n"), &bytes.Buffer{}, q, func(line string) {
				if event := flightServiceEvent(tc.source, line); event != "" {
					events = append(events, flightKernelEvent([]byte("14,43,123456,-;encore flight: "+event)))
				}
			})
			want := ""
			if tc.event != "" {
				want = "kmsg_seq=43 kmsg_us=123456 " + tc.event
			}
			if got := strings.Join(events, ""); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
	for _, line := range []string{
		"14,1,2,-;encore flight: wifi_associated password=secret",
		"14,1,2,-;encore flight: service_recovery id=2 step=app_start result=ok elapsed_s=6 token=private",
		"14,1,2,-;encore flight: service_recovery id=2 step=voice_turn result=ok elapsed_s=6",
		"6,1,2,-;encore flight: app_connected=false",
		"14,1,2,-;encore radio: reset_result=0",
		"6,1,2,-;encore radio: wlan_reset_begin ifindex=13 private",
		"14,bad,2,-;encore flight: wifi_associated",
	} {
		if got := flightKernelEvent([]byte(line)); got != "" {
			t.Fatalf("accepted untrusted fields: %q", got)
		}
	}
	for input, want := range map[string]string{
		"14,4,5,-;encore flight: service_recovery id=2 step=app_start result=ok elapsed_s=6":     "kmsg_seq=4 kmsg_us=5 service_recovery id=2 step=app_start result=ok elapsed_s=6",
		"14,4,5,-;encore flight: service_recovery id=2 step=cooldown result=blocked elapsed_s=0": "kmsg_seq=4 kmsg_us=5 service_recovery id=2 step=cooldown result=blocked elapsed_s=0",
		"6,4,5,-;encore radio: host_assert_state enabled=1 driver=4 reason=37":                   "kmsg_seq=4 kmsg_us=5 radio host_assert_state enabled=1 driver=4 reason=37",
		"6,4,5,-;encore radio: wlan_reset_end success=1 queued=0":                                "kmsg_seq=4 kmsg_us=5 radio wlan_reset_end success=1 queued=0",
		"6,4,5,-;encore radio: wlan_probe_result=-5":                                             "kmsg_seq=4 kmsg_us=5 radio wlan_probe_result=-5",
		"6,4,5,-;[CONNSYS]core dump start ..":                                                    "kmsg_seq=4 kmsg_us=5 radio firmware_dump_start legacy=1",
		"0,4,5,-;Internal error: Oops with private register values":                              "kmsg_seq=4 kmsg_us=5 kernel_fault",
	} {
		if got := flightKernelEvent([]byte(input)); got != want {
			t.Fatalf("kernel summary = %q, want %q", got, want)
		}
	}
	if got := flightKernelEvent([]byte("6,4,5,-;encore radio: assert_signature=private\ntext")); !strings.Contains(got, "assert_signature_sha256=") || strings.Contains(got, "private") || strings.Contains(got, "\n") {
		t.Fatalf("signature was not safely fingerprinted: %q", got)
	}
	cmd := exec.Command("sh", "../../packaging/dhcp.sh", "leasefail")
	cmd.Env = append(os.Environ(), "lease=private\ninjection")
	output, err := cmd.Output()
	if err != nil || string(output) != "encore dhcp: event=leasefail lease_s=0\n" {
		t.Fatalf("DHCP hook leaked unvalidated lease: %q, %v", output, err)
	}
}

func TestFlightCriticalFlushAndFailureRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "flight")
	q := newBootLogQueue()
	q.identity = "kernel=test-kernel\n"
	var ready atomic.Bool
	var attempts atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		keepBootLog(q, dir, []byte("boot-with-failure"), 20*time.Millisecond, func() bool {
			if ready.Load() {
				attempts.Add(1)
				return true
			}
			return false
		})
	}()
	defer func() { close(q.records); <-done }()
	queueBootLog(q, "health before storage ready")
	time.Sleep(60 * time.Millisecond)
	if err := os.MkdirAll(filepath.Join(dir, "current", "log"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Existing boot identity makes the obstruction an append failure, not a
	// different boot. No permissions assumptions (tests also run as root).
	if err := os.WriteFile(filepath.Join(dir, "current", "boot-id"), []byte("boot-with-failure"), 0o600); err != nil {
		t.Fatal(err)
	}
	ready.Store(true)
	deadline := time.Now().Add(3 * time.Second)
	for attempts.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if attempts.Load() < 3 {
		t.Fatal("writer did not retry failed persistence")
	}
	if err := os.Remove(filepath.Join(dir, "current", "log")); err != nil {
		t.Fatal(err)
	}
	queueBootLog(q, "wifi_disconnected reason=4")
	text := waitFlightText(t, filepath.Join(dir, "current", "incident-network"), "wifi_disconnected reason=4")
	for _, marker := range []string{"health before storage ready", "persistence_failures=", "uptime_us=", "seq=", "clock="} {
		if !strings.Contains(text, marker) {
			t.Fatalf("missing %q in recovered evidence: %s", marker, text)
		}
	}
	if strings.Contains(text, "persistence_failures=0") {
		t.Fatal("write failures were hidden")
	}
}

func TestFlightOverflowIsBoundedAndVisible(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "flight")
	q := newBootLogQueue()
	for i := 0; i < 85; i++ {
		queueBootLog(q, fmt.Sprintf("sample=%02d ", i)+strings.Repeat("x", 2000))
	}
	close(q.records)
	keepBootLog(q, dir, []byte("overflow"), time.Hour, func() bool { return true })
	data, err := os.ReadFile(filepath.Join(dir, "current", "log"))
	if err != nil || len(data) > bootLogSegment || !bytes.Contains(data, []byte("dropped=25")) ||
		!bytes.Contains(data, []byte("sample=84")) || bytes.Contains(data, []byte("sample=24")) {
		t.Fatalf("incorrect bounded loss accounting: bytes=%d err=%v", len(data), err)
	}
}

func TestFlightRetainsFrozenIncidentsAcrossBootsAndInterruptedArchive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "flight")
	current := filepath.Join(dir, "current")
	for i := 0; i < 7; i++ {
		if err := beginBootLog(dir, []byte(fmt.Sprintf("boot-%d", i))); err != nil {
			t.Fatal(err)
		}
		prelude := fmt.Sprintf("pre-failure-%d\n", i)
		if err := appendBootLog(current, prelude); err != nil {
			t.Fatal(err)
		}
		incident := "radio firmware_dump_start\nwifi_disconnected reason=4\n"
		if err := appendBootLog(current, incident); err != nil {
			t.Fatal(err)
		}
		if err := freezeFlightIncident(current, incident); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 4; j++ {
			if err := appendBootLog(current, strings.Repeat("later noise\n", 4000)); err != nil {
				t.Fatal(err)
			}
		}
		if err := freezeFlightIncident(current, incident); err != nil {
			t.Fatal(err)
		}
		// Model interruption after archive publication but before previous is
		// removed. Retrying must not duplicate or evict another boot.
		if i == 4 {
			if err := archiveFlightBoot(dir); err != nil {
				t.Fatal(err)
			}
		}
		// Incomplete staging from a killed copy must never become history.
		if i == 3 {
			pending := filepath.Join(dir, "history", ".pending")
			if err := os.MkdirAll(pending, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pending, "boot-id"), []byte("partial"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	dirs := []string{current, filepath.Join(dir, "previous")}
	entries, err := os.ReadDir(filepath.Join(dir, "history"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("history not bounded/deduplicated: %v %v", entries, err)
	}
	for _, entry := range entries {
		dirs = append(dirs, filepath.Join(dir, "history", entry.Name()))
	}
	boots := map[string]bool{}
	for _, path := range dirs {
		id, err := os.ReadFile(filepath.Join(path, "boot-id"))
		if err != nil {
			t.Fatal(err)
		}
		boots[string(id)] = true
		for _, kind := range []string{"radio", "network"} {
			data, err := os.ReadFile(filepath.Join(path, "incident-"+kind))
			if err != nil || !bytes.Contains(data, []byte("pre-failure-"+string(id[len(id)-1:]))) || bytes.Contains(data, []byte("later noise")) {
				t.Fatalf("lost frozen pre-failure evidence for %s: %q %v", id, data, err)
			}
		}
	}
	for _, boot := range []string{"boot-3", "boot-4", "boot-5", "boot-6"} {
		if !boots[boot] {
			t.Fatalf("expected four newest nonempty boots, got %v", boots)
		}
	}
}

func TestFlightSurvivesKilledWriter(t *testing.T) {
	if root := os.Getenv("ENCORE_FLIGHT_TEST_CHILD"); root != "" {
		q := newBootLogQueue()
		go keepBootLog(q, root, []byte("killed-boot"), time.Hour, func() bool { return true })
		queueBootLog(q, "health pre-failure")
		queueBootLog(q, "radio firmware_dump_start")
		waitFlightText(t, filepath.Join(root, "current", "incident-radio"), "firmware_dump_start")
		fmt.Println("incident persisted")
		select {} // Parent kills us without closing the queue or running defers.
	}
	dir := filepath.Join(t.TempDir(), "flight")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFlightSurvivesKilledWriter$")
	cmd.Env = append(os.Environ(), "ENCORE_FLIGHT_TEST_CHILD="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || line != "incident persisted\n" {
		t.Fatalf("critical event was not flushed before the hourly timer: %q %v", line, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected ungraceful process death")
	}
	if err := beginBootLog(dir, []byte("after-power-cycle")); err != nil {
		t.Fatal(err)
	}
	text := waitFlightText(t, filepath.Join(dir, "previous", "incident-radio"), "firmware_dump_start")
	if !strings.Contains(text, "health pre-failure") {
		t.Fatal("lost pre-failure context on restart")
	}
}
