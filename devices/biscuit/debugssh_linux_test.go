//go:build biscuitdevssh

package biscuit

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

func TestDebugSSHOnlyAcceptsPinnedKeyAndDiagnostics(t *testing.T) {
	newKey := func() ssh.Signer {
		t.Helper()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return signer
	}
	host, user, stranger := newKey(), newKey(), newKey()
	line := string(ssh.MarshalAuthorizedKey(user.PublicKey()))
	key, err := debugUserKey(line)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{line + line, `command="diagnose" ` + line, strings.Repeat("x", 2048), ""} {
		if _, err := debugUserKey(bad); err == nil {
			t.Fatal("accepted a key list, key options, or missing key")
		}
	}
	var now unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &now); err != nil {
		t.Fatal(err)
	}
	start, end := now.Nano()-720_000_000, now.Nano()
	root := t.TempDir()
	for path, value := range map[string]string{
		"sys/kernel/notes":                                "abc",
		"sys/bus/i2c/devices/2-0039/name":                 "tsl2540\n",
		"sys/bus/i2c/devices/3-0039/als_measurement":      fmt.Sprintf("1 9 %d %d 0 22 malformed-field\n", start, end),
		"sys/bus/i2c/devices/8-0029/als_measurement":      fmt.Sprintf("2 71 %d %d 21 16 0\n", start, end),
		"sys/firmware/devicetree/base/idme/alscal/value":  "other_factory_field=private-fixture ams_400_0=210,238.667,30 ams_0_0=1,2.000,3\x00",
		"data/encore/diagnostics/system/previous/boot-id": "older-boot\n",
		"data/encore/diagnostics/system/previous/log":     "tsl2540 2-0039: Probe failed.\nother retained line\n",
	} {
		path := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for device, driver := range map[string]string{"8-0029": "tsl258x", "3-0039": "tsl2540"} {
		if err := os.Symlink("../../drivers/"+driver, filepath.Join(root, "sys/bus/i2c/devices", device, "driver")); err != nil {
			t.Fatal(err)
		}
	}
	result := debugSnapshot(t.Context(), root, []byte("other current line\ntsl258x 8-0029: Light sensor found, tsl2584tsv.\n"))
	for _, want := range []string{
		`8-0029 driver="../../drivers/tsl258x" als_measurement=true`,
		fmt.Sprintf("8-0029 light sample: seq=71 start_ns=%d end_ns=%d lux=0.021 ch0=16 ch1=0\n", start, end),
		"Light sensor factory calibration 0 lx target: ch0=1 stored_value=2.000 ch1=3\n",
		"Light sensor factory calibration 400 lx target: ch0=210 stored_value=238.667 ch1=30\n",
		`2-0039 driver="" als_measurement=false`,
		"3-0039 light sample unavailable\n",
		"/sys/kernel/notes sha256: ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
		"/sys/firmware/fdt sha256: unavailable",
		"current kernel probe log:\ntsl258x 8-0029: Light sensor found, tsl2584tsv.",
		"retained previous system probe log:\nboot-id: older-boot\ntsl2540 2-0039: Probe failed.",
	} {
		if !strings.Contains(result, want) {
			t.Errorf("diagnose missing %q in:\n%s", want, result)
		}
	}
	if strings.Contains(result, "other ") || strings.Contains(result, "malformed-field") || strings.Contains(result, "private-fixture") {
		t.Errorf("diagnose included unfiltered data:\n%s", result)
	}
	if err := os.Remove(filepath.Join(root, "sys/bus/i2c/devices/8-0029/driver")); err != nil {
		t.Fatal(err)
	}
	if report := debugSnapshot(t.Context(), root, nil); !strings.Contains(report, "Light sensor factory calibration 400 lx target: ch0=210 stored_value=238.667 ch1=30\n") {
		t.Errorf("diagnose omitted calibration with only a TSL2540 bound:\n%s", report)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serveDebugSSH(l, host, key, result) }()
	t.Cleanup(func() { l.Close(); <-done })
	for _, tc := range []struct {
		name, login string
		auth        ssh.AuthMethod
	}{
		{"wrong key", debugSSHUser, ssh.PublicKeys(stranger)},
		{"root", "root", ssh.PublicKeys(user)},
		{"password", debugSSHUser, ssh.Password("password")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, err := ssh.Dial("tcp", l.Addr().String(), &ssh.ClientConfig{User: tc.login, Auth: []ssh.AuthMethod{tc.auth}, HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: time.Second})
			if err == nil {
				client.Close()
				t.Fatal("accepted unauthorized login")
			}
		})
	}
	for _, command := range []string{"diagnose; id", "", "diagnose"} {
		client, err := ssh.Dial("tcp", l.Addr().String(), &ssh.ClientConfig{User: debugSSHUser, Auth: []ssh.AuthMethod{ssh.PublicKeys(user)}, HostKeyCallback: ssh.FixedHostKey(host.PublicKey()), Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if forwarded, err := client.Dial("tcp", "127.0.0.1:22"); err == nil {
			forwarded.Close()
			client.Close()
			t.Fatal("allowed port forwarding")
		}
		session, err := client.NewSession()
		if err != nil {
			client.Close()
			t.Fatal(err)
		}
		if command == "" {
			if err := session.Shell(); err == nil {
				t.Error("allowed an interactive shell")
			}
		} else if out, err := session.Output(command); command == "diagnose" && (err != nil || string(out) != result) {
			t.Errorf("diagnose output = %q, err = %v", out, err)
		} else if command != "diagnose" && (err == nil || len(out) != 0) {
			t.Errorf("accepted an unexpected command: output = %q, err = %v", out, err)
		}
		session.Close()
		client.Close()
	}
}
