//go:build biscuitdevssh

package biscuit

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

const (
	debugSSHWindow = 15 * time.Minute
	debugSSHUser   = "diagnostics"
	debugSSHUID    = 65534 // No shell, supplementary groups, or writable home.
	debugHostKey   = "/data/encore/debug-ssh-host.seed"
)

type debugSSHConfig struct {
	HostSeed  []byte
	UserKey   []byte
	Report    string
	Remaining time.Duration
}

func init() { debugSSHActions = devDebugSSHActions }

func devDebugSSHActions(ctx context.Context) []*esphome.Action {
	var mu sync.Mutex
	var cancel context.CancelFunc
	var done chan struct{}
	return []*esphome.Action{
		{Name: "debug_ssh_open", Description: "Open 15 minutes of diagnostics-only SSH with one Ed25519 public key", Answers: true,
			Args: []esphome.Arg{{Name: "public_key", Type: esphome.ArgString}}, Run: func(c esphome.Call) (any, error) {
				mu.Lock()
				defer mu.Unlock()
				if done != nil {
					select {
					case <-done:
					default:
						return nil, errors.New("debug SSH is already open; close it before changing the key")
					}
				}
				key, err := debugUserKey(c.String("public_key"))
				if err != nil {
					return nil, err
				}
				window, stop := context.WithTimeout(ctx, debugSSHWindow)
				finished, info, err := startDebugSSH(window, key)
				if err != nil {
					stop()
					return nil, err
				}
				cancel, done = stop, finished
				return info, nil
			}},
		{Name: "debug_ssh_close", Description: "Close the diagnostics SSH window and disconnect its clients", Answers: true,
			Run: func(esphome.Call) (any, error) {
				mu.Lock()
				defer mu.Unlock()
				if done != nil {
					cancel()
					<-done
					done = nil
				}
				return map[string]bool{"closed": true}, nil
			}},
	}
}

func debugUserKey(line string) (ssh.PublicKey, error) {
	if len(line) <= 1024 && !strings.ContainsAny(strings.TrimSpace(line), "\r\n") {
		key, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(line))
		if err == nil && key.Type() == ssh.KeyAlgoED25519 && len(options) == 0 && len(bytes.TrimSpace(rest)) == 0 {
			return key, nil
		}
	}
	return nil, errors.New("provide one plain ssh-ed25519 public key")
}

func startDebugSSH(ctx context.Context, key ssh.PublicKey) (chan struct{}, map[string]any, error) {
	ip := wlanIPv4()
	if ip == nil {
		return nil, nil, errors.New("debug SSH requires a Wi-Fi IPv4 address")
	}
	seed, err := debugHostSeed()
	if err != nil {
		return nil, nil, errors.New("debug SSH host key unavailable")
	}
	log := make([]byte, 256<<10)
	// SYSLOG_ACTION_READ_ALL snapshots the kernel ring without consuming it.
	n, err := unix.Klogctl(3, log)
	if err != nil {
		log = nil
	} else {
		log = log[:n]
	}
	report := debugSnapshot(ctx, "/", log)
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip, Port: 22})
	if err != nil {
		return nil, nil, errors.New("could not open debug SSH listener")
	}
	defer l.Close()
	fd, err := l.File()
	if err != nil {
		return nil, nil, errors.New("could not pass debug SSH listener")
	}
	defer fd.Close()
	deadline, _ := ctx.Deadline()
	payload, err := json.Marshal(debugSSHConfig{HostSeed: seed, UserKey: key.Marshal(), Report: report, Remaining: time.Until(deadline)})
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, "/proc/self/exe", "--debug-ssh-worker")
	cmd.ExtraFiles = []*os.File{fd}
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Env = []string{}
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{Uid: debugSSHUID, Gid: debugSSHUID},
		Pdeathsig:  syscall.SIGKILL,
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, errors.New("could not start unprivileged debug SSH worker")
	}
	finished := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(finished)
	}()
	host, _ := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(seed))
	return finished, map[string]any{
		"address": ip.String(), "port": 22, "user": debugSSHUser, "command": "diagnose",
		"expires_at": deadline.UTC().Format(time.RFC3339), "host_key": strings.TrimSpace(string(ssh.MarshalAuthorizedKey(host.PublicKey()))),
		"host_fingerprint": ssh.FingerprintSHA256(host.PublicKey()),
	}, nil
}

func debugHostSeed() ([]byte, error) {
	// The data directory is verified root-owned and 0700 before boot starts the app.
	seed, err := os.ReadFile(debugHostKey)
	if err == nil && len(seed) == ed25519.SeedSize {
		return seed, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("invalid debug SSH host key")
	}
	seed = make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(debugHostKey, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(seed)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		_ = os.Remove(debugHostKey)
		return nil, err
	}
	return seed, nil
}

var debugProbeLine = regexp.MustCompile(`(?i)tsl2540|tsl258[34x]|\b[0-9]+-00(?:29|39)\b`)

var debugALSPoint = regexp.MustCompile(`^ams_(0|400)_0=([0-9]{1,5}),([0-9]{1,10}(?:\.[0-9]{1,9})?)(?:,([0-9]{1,5}))?$`)

func writeDebugALSCalibration(b *strings.Builder, root string) {
	const label = "TSL2584TSV factory calibration"
	const limit = 1024
	f, err := os.Open(filepath.Join(root, "/sys/firmware/devicetree/base/idme/alscal/value"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(b, label+": property absent")
		} else {
			fmt.Fprintln(b, label+": property unreadable")
		}
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		fmt.Fprintln(b, label+": property unreadable")
		return
	}
	var points [2][]string
	var seen [2]bool
	for _, field := range strings.Fields(strings.TrimRight(string(data), "\x00")) {
		key, _, _ := strings.Cut(field, "=")
		var i int
		switch key {
		case "ams_0_0":
		case "ams_400_0":
			i = 1
		default:
			continue
		}
		if seen[i] {
			points[i] = nil
		} else {
			points[i] = debugALSPoint.FindStringSubmatch(field)
		}
		seen[i] = true
	}
	for i, point := range points {
		fmt.Fprintf(b, "%s %d lx target:", label, i*400)
		if point == nil || (i == 0 && point[4] == "") {
			fmt.Fprintln(b, " no usable record")
			continue
		}
		fmt.Fprintf(b, " ch0=%s stored_value=%s", point[2], point[3])
		if point[4] != "" {
			fmt.Fprintf(b, " ch1=%s", point[4])
		}
		fmt.Fprintln(b)
	}
}

func debugSnapshot(ctx context.Context, root string, kernelLog []byte) string {
	var b strings.Builder
	for _, path := range []string{"/proc/sys/kernel/osrelease", "/proc/version", "/proc/sys/kernel/random/boot_id", "/run/encore/slot", "/etc/encore-display-version"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			data = []byte("unavailable")
		}
		fmt.Fprintf(&b, "%s: %s\n", path, strings.TrimSpace(string(data)))
	}
	for _, path := range []string{"/sys/kernel/notes", "/sys/firmware/fdt"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || len(data) == 0 {
			fmt.Fprintf(&b, "%s sha256: unavailable\n", path)
		} else {
			fmt.Fprintf(&b, "%s sha256: %x\n", path, sha256.Sum256(data))
		}
	}
	// Bound the entire light snapshot, even if multiple I²C buses have one.
	lightCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	hasTSL2584Measurement := false
	for _, sensor := range [...]struct{ address, driver string }{{"29", "tsl258x"}, {"39", "tsl2540"}} {
		address := sensor.address
		devices, _ := filepath.Glob(filepath.Join(root, "/sys/bus/i2c/devices/*-00"+address))
		if len(devices) == 0 {
			fmt.Fprintf(&b, "no I2C device at address 0x%s\n", address)
		}
		for _, device := range devices {
			driver, _ := os.Readlink(filepath.Join(device, "driver"))
			path := filepath.Join(device, "als_measurement")
			info, err := os.Stat(path)
			name := filepath.Base(device)
			fmt.Fprintf(&b, "%s driver=%q als_measurement=%t\n", name, driver, err == nil)
			if filepath.Base(driver) != sensor.driver || err != nil || !info.Mode().IsRegular() {
				continue
			}
			hasTSL2584Measurement = hasTSL2584Measurement || address == "29"
			m, err := biscuitLight(path).measure(lightCtx)
			if err != nil {
				fmt.Fprintf(&b, "%s light sample unavailable\n", name)
				continue
			}
			fmt.Fprintf(&b, "%s light sample: seq=%d start_ns=%d end_ns=%d lux=%g ch0=%d ch1=%d\n",
				name, m.seq, m.start, m.end, m.reading.Lux, m.channel0, m.channel1)
		}
	}
	if hasTSL2584Measurement {
		writeDebugALSCalibration(&b, root)
	}
	b.WriteString("current kernel probe log:\n")
	if kernelLog == nil {
		b.WriteString("kernel log unavailable\n")
	} else {
		writeDebugProbeLines(&b, kernelLog)
	}
	previous := filepath.Join(root, "/data/encore/diagnostics/system/previous")
	b.WriteString("retained previous system probe log:\n")
	if id, err := os.ReadFile(filepath.Join(previous, "boot-id")); err == nil {
		fmt.Fprintf(&b, "boot-id: %s\n", strings.TrimSpace(string(id)))
	}
	var priorLog []byte
	for _, name := range []string{"log.1", "log"} {
		file, err := os.Open(filepath.Join(previous, name))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(file, 64<<10))
		file.Close()
		if err == nil {
			priorLog = append(priorLog, data...)
			priorLog = append(priorLog, '\n')
		}
	}
	if priorLog == nil {
		b.WriteString("previous system log unavailable\n")
	} else {
		writeDebugProbeLines(&b, priorLog)
	}
	return b.String()
}

func writeDebugProbeLines(b *strings.Builder, log []byte) {
	var matches []string
	for line := range strings.SplitSeq(string(log), "\n") {
		if len(line) <= 512 && debugProbeLine.MatchString(line) {
			matches = append(matches, line)
		}
	}
	if len(matches) == 0 {
		b.WriteString("no matching probe lines\n")
	}
	for _, line := range matches[max(0, len(matches)-40):] {
		fmt.Fprintln(b, line)
	}
}

// RunDebugSSHWorker runs only in the child started by the paired API. The
// worker has no shell and receives only a listener, keys, and a fixed report.
func RunDebugSSHWorker() error {
	if os.Getuid() != debugSSHUID || os.Geteuid() != debugSSHUID || os.Getgid() != debugSSHUID || os.Getegid() != debugSSHUID {
		return errors.New("debug SSH worker must run unprivileged")
	}
	var input debugSSHConfig
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 64<<10)).Decode(&input); err != nil || len(input.HostSeed) != ed25519.SeedSize ||
		input.Remaining <= 0 || input.Remaining > debugSSHWindow {
		return errors.New("invalid debug SSH worker input")
	}
	// Bound the child's lifetime independently of the parent's timer.
	timer := time.AfterFunc(input.Remaining, func() { os.Exit(0) })
	defer timer.Stop()
	key, err := ssh.ParsePublicKey(input.UserKey)
	if err != nil || key.Type() != ssh.KeyAlgoED25519 {
		return errors.New("invalid debug SSH worker key")
	}
	host, _ := ssh.NewSignerFromKey(ed25519.NewKeyFromSeed(input.HostSeed))
	fd := os.NewFile(3, "debug SSH listener")
	l, err := net.FileListener(fd)
	fd.Close()
	if err != nil {
		return err
	}
	defer l.Close()
	return serveDebugSSH(l, host, key, input.Report)
}

func serveDebugSSH(l net.Listener, host ssh.Signer, key ssh.PublicKey, report string) error {
	allowed := key.Marshal()
	config := &ssh.ServerConfig{
		MaxAuthTries:            2,
		PublicKeyAuthAlgorithms: []string{ssh.KeyAlgoED25519},
		PublicKeyCallback: func(conn ssh.ConnMetadata, offered ssh.PublicKey) (*ssh.Permissions, error) {
			if conn.User() != debugSSHUser || subtle.ConstantTimeCompare(allowed, offered.Marshal()) != 1 {
				return nil, errors.New("debug SSH key rejected")
			}
			return nil, nil
		},
	}
	config.AddHostKey(host)
	slots := make(chan struct{}, 4)
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots; c.Close() }()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				conn, channels, requests, err := ssh.NewServerConn(c, config)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				for incoming := range channels {
					if incoming.ChannelType() != "session" {
						_ = incoming.Reject(ssh.Prohibited, "debug SSH does not forward connections")
						continue
					}
					ch, requests, err := incoming.Accept()
					if err != nil {
						return
					}
					defer ch.Close()
					for req := range requests {
						var exec struct{ Command string }
						ok := req.Type == "exec" && ssh.Unmarshal(req.Payload, &exec) == nil && exec.Command == "diagnose"
						_ = req.Reply(ok, nil)
						if ok {
							_, _ = io.WriteString(ch, report)
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{}))
							return
						}
					}
					return
				}
			}()
		default:
			c.Close()
		}
	}
}
