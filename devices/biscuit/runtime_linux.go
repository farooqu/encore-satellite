package biscuit

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/libp2p/zeroconf/v2"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/mdns"

	"github.com/farooqu/encore-satellite/backends/bluetooth"
	esphomeadapter "github.com/farooqu/encore-satellite/backends/esphome"
	"github.com/farooqu/encore-satellite/backends/esphome/announcements"
	"github.com/farooqu/encore-satellite/backends/esphome/sensors"
	"github.com/farooqu/encore-satellite/backends/incubator"
	"github.com/farooqu/encore-satellite/core/ble"
	"github.com/farooqu/encore-satellite/core/session"
	"github.com/farooqu/encore-satellite/platforms/linux"
	"github.com/farooqu/encore-satellite/platforms/linux/alsa"
	"github.com/farooqu/encore-satellite/platforms/linuxble/bluez"
)

func packagedExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func (d *biscuitControls) controlInfo(name string, mac net.HardwareAddr) esphome.Info {
	var version string
	if d.updates != nil {
		version = d.updates.displayVersion
		if version == "" {
			version = d.updates.client.Installed.CoreVersion
		}
	}
	friendlyName := fmt.Sprintf("Encore Echo Dot · %02X%02X", mac[4], mac[5])
	return esphomeadapter.DeviceInfo(esphome.Info{Name: name, FriendlyName: friendlyName, MACAddress: mac.String(),
		Manufacturer: "Amazon", Model: "Echo Dot (2nd gen)", Version: version})
}

// Run opens the real host before exposing this package's sole Incubator backend. It does
// not provision the base, start Wi-Fi, execute shell commands or run HTTP control.
// ReadyPath is ephemeral startup readiness, NOT a hardware qualification result.
func Run(parent context.Context, c Config, probeReference bool) (runErr error) {
	_ = os.Remove(ReadyPath)
	defer os.Remove(ReadyPath)
	gate := linux.NewPrivacy(func() (bool, error) { return linux.ReadPrivacy(privacyState) })
	mutedNow := func() bool { muted, _ := gate.Check(nil); return muted }
	_, keyErr := os.Stat(KeyPath)
	onboarding := errors.Is(keyErr, os.ErrNotExist)
	startupComplete := false
	defer func() {
		if onboarding && !startupComplete && runErr != nil && parent.Err() == nil && wlanIPv4() != nil {
			reportSetupStartupFailure(parent, mutedNow)
		}
	}()
	if err := syscall.Sethostname([]byte(c.Name)); err != nil {
		return fmt.Errorf("dot: setting configured hostname: %w", err)
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	iface, err := net.InterfaceByName("wlan0")
	if err != nil || len(iface.HardwareAddr) != 6 {
		return errors.New("dot: wlan0 with a real six-byte MAC is required")
	}
	mac := iface.HardwareAddr
	if mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return errors.New("dot: invalid wlan0 MAC")
	}
	addresses, err := interfaceIPv4(iface)
	if err != nil {
		return err
	}
	var ips []net.IP
	for _, address := range addresses {
		ips = append(ips, net.ParseIP(address))
	}
	if len(ips) == 0 {
		return errors.New("dot: wlan0 IPv4 address is required before startup")
	}
	baseGeneration, err := os.ReadFile("/run/encore/bluetooth-ready")
	if err != nil || len(baseGeneration) == 0 {
		return errors.New("dot: Bluetooth base is not running")
	}
	// Required BLE base is validated even when the optional proxy is OFF.
	if err = bluez.Validate(ctx); err != nil {
		return fmt.Errorf("dot: required Bluetooth base: %w", err)
	}
	controls := &biscuitControls{}
	if controls.updates, err = newARM64Updates("/data/encore/arm64-update-channel.json", "/run/encore/arm64-installed.json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read ARM64 boot identity: %w", err)
	}
	apiInfo := controls.controlInfo(c.Name, mac)
	apiAd := mdns.Config{Name: apiInfo.Name, FriendlyName: apiInfo.FriendlyName, Port: esphome.DefaultPort, MACAddress: apiInfo.MACAddress, Version: apiInfo.ESPHomeVersion, Platform: "encore", Board: "biscuit", IPs: ips}
	if err = os.MkdirAll("/run/encore", 0755); err != nil {
		return err
	}
	markReady := func() error { return os.WriteFile(ReadyPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0644) }
	if err = os.WriteFile(ringPath+"boot_animation", []byte("0"), 0644); err != nil {
		return err
	}
	devices, err := openButtons()
	if err != nil {
		return err
	}
	var workers sync.WaitGroup
	failed := make(chan error, len(devices)+6)
	start := func(run func() error) { workers.Go(func() { failed <- run() }) }
	stop := sync.OnceFunc(func() {
		_ = os.Remove(ReadyPath)
		cancel()
		for _, d := range devices {
			_ = d.Close()
		}
		workers.Wait()
	})
	defer stop()
	var buttonsAudio atomic.Pointer[buttonAudio]
	apiAction := make(chan struct{})
	for _, d := range devices {
		start(func() error { return buttons(ctx, d, gate, buttonsAudio.Load, apiAction) })
	}
	feedback, stopFeedback := startSetupFeedback(ctx, mutedNow)
	defer stopFeedback()
	start(func() error {
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		nextAddressCheck := time.Now().Add(time.Second)
		for {
			select {
			case <-ctx.Done():
				return nil
			case now := <-t.C:
				if !now.Before(nextAddressCheck) {
					nextAddressCheck = now.Add(time.Second)
					current, err := interfaceIPv4(iface)
					if err != nil || !slices.Equal(current, addresses) {
						// The separately supervised network worker owns rollback.
						return errors.New("dot: network address changed; reinitialization required")
					}
				}
				generation, err := os.ReadFile("/run/encore/bluetooth-ready")
				if err != nil || string(generation) != string(baseGeneration) {
					return errors.New("dot: Bluetooth base restarted; reinitialization required")
				}
			}
		}
	})
	paired := make(chan esphome.PSK, 1)
	workers.Go(func() {
		// A functioning onboarding runtime is healthy even if the owner has
		// not paired yet. Do not require capture to pass first-boot slot health.
		key, err := waitForESPHomeKey(ctx, KeyPath, apiAction, apiInfo, apiAd, markReady, feedback.emit)
		if err != nil {
			failed <- err
			return
		}
		paired <- key
	})
	var key esphome.PSK
	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		if ctx.Err() != nil {
			return nil
		}
		return err
	case key = <-paired:
	}
	if ctx.Err() != nil {
		return nil
	}
	_ = os.Remove(ReadyPath)
	stopFeedback() // Stop a stale prompt and release the setup-only speaker/ring.
	finishing := setupEvent{haWorking, time.Now()}

	// No capture, voice listener, or normal ESPHome controls exist until
	// the saved key has been validated and the pairing window has closed.
	mixer, err := alsa.OpenMixer(0)
	if err != nil {
		return err
	}
	defer mixer.Close()
	defer mixer.SetEnum("Ext_Speaker_Amp_Switch", "Off")
	if err = configureMixer(mixer); err != nil {
		return fmt.Errorf("dot: speaker routing: %w", err)
	}
	pcm, err := openSpeakerPCM()
	if err != nil {
		return err
	}
	player := newSpeaker(pcm)
	defer player.Close()
	mic, err := alsa.OpenPrepared(0, 24, alsa.Config{Channels: 9, Rate: 16000, Format: alsa.FormatS24_3LE, Bits: 24, PeriodSize: 320, Periods: 8})
	if err != nil {
		return err
	}
	defer mic.Close()
	if err = configureMic(mixer); err != nil {
		return fmt.Errorf("dot: microphone routing: %w", err)
	}
	loss, err := captureLossMonitor(mixer)
	if err != nil {
		return err
	}
	engine := session.New(player)
	engine.SetActivityHandler(player.SetVoiceActive)
	// An unreadable state is muted; the capture worker keeps checking it.
	muted, _ := gate.Check(nil)
	player.SetMusicPrivacy(muted)
	engine.SetMuted(muted)
	ringPolicy, err := loadRingSettings(ringSettingsPath)
	if err != nil {
		return err
	}
	ring := &ringRenderer{volume: player.volumeFeedback, write: writeScaledRing}
	if onboarding {
		err = ring.writeFrame(finishing.frame(time.Now(), muted, ringPolicy.snapshot()))
	} else {
		err = ring.update(engine.Snapshot(), captureReading{}, time.Now(), ringPolicy.snapshot())
	}
	if err != nil {
		return err
	}
	defer func() {
		engine.SetMuted(true)
		_ = ring.update(engine.Snapshot(), captureReading{}, time.Now(), ringPolicy.snapshot())
	}()
	if err = mixer.SetEnum("Ext_Speaker_Amp_Switch", "On"); err != nil {
		return err
	}
	scanner, err := bluez.OpenScanner(ctx)
	if err != nil {
		return err
	}
	defer scanner.Close()
	saved := &settings{path: ConfigPath, config: c}
	proxy := bluetooth.New(scanner, bluetooth.Options{
		Enabled: c.BluetoothProxy, Pairing: true, ModeSwitch: scanner.SupportsScanModeSwitch(),
		// HA defaults to Auto for an active-configured proxy. Auto requests
		// passive scanning except during on-demand active windows.
		DefaultActive: true,
		SaveEnabled: func(enabled bool) error {
			return saved.update(func(next *Config) { next.BluetoothProxy = enabled })
		},
		OpenCentral: func(value func(string, uint16, []byte), lost func(string)) (ble.Central, error) {
			return bluez.OpenCentral(value, lost)
		},
	})
	admin, err := newManagement()
	if err != nil {
		return err
	}
	controls.Proxy, controls.player, controls.management, controls.ring = proxy, player, admin, ringPolicy
	controls.announcements, controls.microphone = announcements.New(engine), sensors.NewMicrophone(muted)
	// The production ALSA mixer provides the same music output contract on
	// both bases. Gate on the shipped companion, not the kernel or Go arch.
	if packagedExecutable(musicExecutable) {
		controls.music = newMusic(c, saved, player)
	} else if c.Sendspin {
		log.Print("Sendspin configured but companion is not installed; voice and BLE remain available")
	}
	voiceListener, err := net.Listen("tcp4", ":6055")
	if err != nil {
		return err
	}
	defer voiceListener.Close()
	voiceAd, err := zeroconf.RegisterProxy(c.Name, "_voice-incubator._tcp", "local.", 6055, c.Name, addresses, []string{"mac=" + mac.String(), "protocol=2"}, []net.Interface{*iface})
	if err != nil {
		return err
	}
	defer voiceAd.Shutdown()
	log.Print("Incubator is unencrypted and unauthenticated; use a trusted LAN only")
	// Stop the workers before releasing the descriptors they use.
	defer func() {
		engine.SetMuted(true)
		stop()
	}()
	buttonsAudio.Store(&buttonAudio{engine: engine, player: player, music: controls.music})
	start(func() error {
		select {
		case <-ctx.Done():
			return nil
		case <-player.Done():
			return player.Err()
		}
	})
	apiAd.Encrypted, apiAd.Provisionable = true, false
	apiStarted := make(chan struct{})
	start(func() error {
		return serveAdvertisedAPI(apiAd, func(l net.Listener) error {
			close(apiStarted)
			return controls.Serve(ctx, l, apiInfo, key)
		})
	})
	voice := &incubator.Server{Engine: engine, Name: c.Name, MAC: mac.String(), Version: "0.1.0-dev.0", EnableModels: true, CallAEC: true, MonitorAEC: true}
	start(func() error {
		return voice.Serve(ctx, voiceListener)
	})
	meter := &captureMeter{origin: time.Now()}
	var completeCue atomic.Pointer[setupEvent]
	start(func() error {
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		connected := false
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-t.C:
				now := time.Now()
				reading := meter.snapshot(now)
				state := voice.Snapshot(reading.ready)
				if state.Connected != connected {
					connected = state.Connected
					log.Printf("encore flight: app_connected=%t", connected)
				}
				cue := completeCue.Load()
				if onboarding && cue == nil {
					if e := ring.writeFrame(finishing.frame(now, state.Muted || mutedNow(), ringPolicy.snapshot())); e != nil {
						return e
					}
					continue
				}
				if cue != nil && now.Sub(cue.at) < setupFlash {
					muted := state.Muted || mutedNow()
					if mode := ringMode(state); muted || mode == "idle" || mode == "unavailable" || mode == "queued" || mode == "output" && state.Output.Owner == "announcement" {
						if e := ring.writeFrame(cue.frame(now, muted, ringPolicy.snapshot())); e != nil {
							return e
						}
						continue
					}
				}
				if e := ring.update(state, reading, now, ringPolicy.snapshot()); e != nil {
					return e
				}
				if ringMode(state) == "monitor" {
					engine.ConfirmMonitor(state.MonitorID)
				}
			}
		}
	})
	ready := make(chan struct{}, 1)
	var probe *referenceProbe
	if probeReference {
		probe = &referenceProbe{reports: make(chan referenceReport, 1)}
	}
	aec := &loopbackAEC{}
	start(func() error {
		return capture(ctx, mic, loss, gate, voice, meter, probe, aec, func() { ready <- struct{}{} }, player.SetMusicPrivacy, controls.microphone.SetMuted)
	})
	apiReady := (<-chan struct{})(apiStarted)
	captureReady := false
	for {
		select {
		case <-apiReady:
			apiReady = nil
		case <-ready:
			if err = markReady(); err != nil {
				return err
			}
			captureReady = true
			log.Printf("Encore %s ready (Incubator package); Action or app-pushed MixedNet wake models", c.Name)
			if probe != nil {
				workers.Go(func() {
					marker := fmt.Sprintf("/run/encore/aec-probe/arm.%d", os.Getpid())
					err := probe.run(ctx, marker, gate, 2*time.Minute)
					log.Printf("dot: reference probe stopped reason=%q; observation only", err.Error())
				})
			}
		case err = <-failed:
			engine.SetMuted(true)
			if err == nil && ctx.Err() == nil {
				return errors.New("dot: runtime worker stopped unexpectedly")
			}
			return err
		case <-ctx.Done():
			return nil
		}
		if !startupComplete && apiReady == nil && captureReady {
			startupComplete = true
			if onboarding {
				completeCue.Store(&setupEvent{pairingComplete, time.Now()})
				workers.Go(func() {
					clipCtx, cancel := context.WithTimeout(ctx, setupSpeechLimit)
					defer cancel()
					_, _ = engine.Announce(clipCtx, pairingComplete.stream)
				})
			}
		}
	}
}

func interfaceIPv4(iface *net.Interface) ([]string, error) {
	addrs, err := iface.Addrs()
	if err != nil {
		return nil, err
	}
	var addresses []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsUnspecified() && !n.IP.IsLinkLocalUnicast() {
			addresses = append(addresses, n.IP.String())
		}
	}
	slices.Sort(addresses)
	return addresses, nil
}
