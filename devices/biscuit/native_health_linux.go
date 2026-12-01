package biscuit

import (
	"context"
	"errors"
	"log"
	"net"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/mdns"

	"github.com/farooqu/encore-satellite/devices/biscuit/internal/nativeab"
)

// RunNativeManagement preserves the paired firmware controls after the voice
// runtime has stopped. It never opens audio or exposes a pairing endpoint.
func RunNativeManagement(ctx context.Context, cfg Config) error {
	u, err := newARM64Updates("/data/encore/arm64-update-channel.json", "/run/encore/arm64-installed.json")
	if err != nil {
		return err
	}
	if u.client.Installed.Target != nativeab.Target {
		return errors.New("management-only runtime requires native A/B")
	}
	key, err := noiseKey(KeyPath)
	if err != nil {
		return err
	}
	iface, err := net.InterfaceByName("wlan0")
	if err != nil {
		return err
	}
	ip := wlanIPv4()
	if ip == nil || len(iface.HardwareAddr) != 6 {
		return errors.New("management-only runtime requires configured Wi-Fi")
	}
	m, err := newManagement()
	if err != nil {
		return err
	}
	d := &biscuitControls{management: m, updates: u}
	info := d.controlInfo(cfg.Name, iface.HardwareAddr)
	ad := mdns.Config{Name: info.Name, FriendlyName: info.FriendlyName, Port: esphome.DefaultPort,
		MACAddress: info.MACAddress, Version: info.ESPHomeVersion, Platform: "encore", Board: "biscuit",
		IPs: []net.IP{ip}, Encrypted: true}
	return serveAdvertisedAPI(ad, func(l net.Listener) error {
		log.Print("dot: voice unavailable; paired management and firmware updates remain available")
		return d.Serve(ctx, l, info, key)
	})
}
