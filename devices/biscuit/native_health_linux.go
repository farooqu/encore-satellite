package biscuit

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"strconv"
	"time"

	"github.com/flynn/noise"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"github.com/ygelfand/go-esphome-device/mdns"
	"google.golang.org/protobuf/proto"

	"github.com/farooqu/encore-satellite/devices/biscuit/internal/nativeab"
)

// Internal, read-only action on the paired API; not an entity advertised to HA.
var firmwareHealthKey = (&esphome.Base{ObjectID: "action:encore_ota_firmware_health"}).Key()

func (d *biscuitControls) firmwareHealth(c *esphome.Conn, req *api.ExecuteServiceRequest) error {
	if !req.ReturnResponse || !c.Encrypted() || len(req.Args) != 0 {
		return nil
	}
	response := &api.ExecuteServiceResponse{CallId: req.CallId}
	u := d.updates
	switch {
	case u == nil || u.client.Installed.Target != nativeab.Target || u.arm64 == nil || u.displayVersion == "":
		response.ErrorMessage = "firmware_management_unavailable"
	default:
		if _, err := u.arm64.InstalledHighWater(u.client.Installed); err != nil {
			response.ErrorMessage = "revision_state_unavailable"
		} else {
			response.Success = true
			response.ResponseData, _ = json.Marshal(u.displayVersion)
		}
	}
	return c.Send(response)
}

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
	m, err := newManagement(ctx)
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

// CheckOTAManagement proves local access to firmware state from the booted
// version using the saved pairing key. Errors are fixed labels safe to log.
// This does not probe HA or download OTA.
func CheckOTAManagement(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	key, err := noiseKey(KeyPath)
	if err != nil {
		return errors.New("pairing_key_unavailable")
	}
	boot, version, err := loadARM64Boot("/run/encore/arm64-installed.json")
	if err != nil || boot.Target != nativeab.Target || version == "" {
		return errors.New("boot_identity_unavailable")
	}
	_, address, err := (systemWiFi{}).observe(ctx)
	if err != nil || address == "" {
		return errors.New("wifi_not_ready")
	}
	return probeFirmwareState(ctx, net.JoinHostPort(address, strconv.Itoa(esphome.DefaultPort)), key, version)
}

// The ESPHome SDK serves Noise connections but has no controller client. This
// local read-only probe implements just the handshake and firmware state query.
func probeFirmwareState(ctx context.Context, address string, key esphome.PSK, version string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
	if err != nil {
		return errors.New("management_connect_failed")
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	if err := c.SetDeadline(deadline); err != nil {
		return errors.New("management_connect_failed")
	}
	handshakeFailed := errors.New("management_handshake_failed")
	invalid := errors.New("firmware_response_invalid")
	unavailable := errors.New("firmware_response_unavailable")
	write := func(b []byte) error {
		_, err := c.Write(append([]byte{1, byte(len(b) >> 8), byte(len(b))}, b...))
		return err
	}
	read := func() ([]byte, error) {
		var header [3]byte
		if _, err := io.ReadFull(c, header[:]); err != nil {
			return nil, err
		}
		if header[0] != 1 {
			return nil, invalid
		}
		b := make([]byte, binary.BigEndian.Uint16(header[1:]))
		_, err := io.ReadFull(c, b)
		return b, err
	}
	hs, err := noise.NewHandshakeState(noise.Config{CipherSuite: noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256),
		Pattern: noise.HandshakeNN, Initiator: true, Prologue: []byte("NoiseAPIInit\x00\x00"), PresharedKey: key[:]})
	if err != nil {
		return handshakeFailed
	}
	intro, _, _, err := hs.WriteMessage([]byte{0}, nil)
	if err != nil {
		return handshakeFailed
	}
	if err = write(nil); err != nil {
		return handshakeFailed
	}
	if _, err = read(); err != nil { // Unauthenticated name announcement is not evidence.
		return handshakeFailed
	}
	if err = write(intro); err != nil {
		return handshakeFailed
	}
	reply, err := read()
	if err != nil || len(reply) == 0 || reply[0] != 0 {
		return handshakeFailed
	}
	_, tx, rx, err := hs.ReadMessage(nil, reply[1:])
	if err != nil {
		return handshakeFailed
	}
	for _, req := range []proto.Message{
		&api.HelloRequest{ClientInfo: "Encore OTA health", ApiVersionMajor: 1, ApiVersionMinor: 12},
		&api.ExecuteServiceRequest{Key: firmwareHealthKey, CallId: 1, ReturnResponse: true},
	} {
		info, _ := esphome.Lookup(req)
		body, err := proto.Marshal(req)
		if err != nil {
			return invalid
		}
		frame := binary.BigEndian.AppendUint16(nil, uint16(info.ID))
		frame = binary.BigEndian.AppendUint16(frame, uint16(len(body)))
		sealed, err := tx.Encrypt(nil, nil, append(frame, body...))
		if err != nil {
			return invalid
		}
		if err = write(sealed); err != nil {
			return unavailable
		}
	}
	state, _ := esphome.Lookup(&api.ExecuteServiceResponse{})
	for {
		packet, err := read()
		if err != nil {
			return unavailable
		}
		frame, err := rx.Decrypt(nil, nil, packet)
		if err != nil || len(frame) < 4 || int(binary.BigEndian.Uint16(frame[2:4])) != len(frame)-4 {
			return invalid
		}
		if uint32(binary.BigEndian.Uint16(frame[:2])) != state.ID {
			continue
		}
		var response api.ExecuteServiceResponse
		if proto.Unmarshal(frame[4:], &response) != nil || response.CallId != 1 {
			return invalid
		}
		if !response.Success {
			switch response.ErrorMessage {
			case "firmware_management_unavailable", "revision_state_unavailable":
				return errors.New(response.ErrorMessage)
			default:
				return invalid
			}
		}
		var reported string
		if json.Unmarshal(response.ResponseData, &reported) != nil {
			return invalid
		}
		if reported != version {
			return errors.New("firmware_version_mismatch")
		}
		return nil
	}
}
