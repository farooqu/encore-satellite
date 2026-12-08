package biscuit

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flynn/noise"
	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"

	"github.com/farooqu/encore-satellite/backends/bluetooth"
	"github.com/farooqu/encore-satellite/core/ble"
	"github.com/farooqu/encore-satellite/devices/biscuit/internal/nativeab"
	"github.com/farooqu/encore-satellite/platforms/linuxupdate"
)

type managementRadio struct{}

func (managementRadio) Scan(ctx context.Context, _ bool, ready func() error, _ func(ble.Advertisement)) error {
	if err := ready(); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

type firmwareProbeStore struct {
	arm64UpdateStore
	err error
}

func (s firmwareProbeStore) InstalledHighWater(linuxupdate.Manifest) (int64, error) {
	return 108, s.err
}

func TestOTAManagementProbeRequiresAuthenticatedFirmwareState(t *testing.T) {
	key, err := esphome.GeneratePSK()
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := esphome.GeneratePSK()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, wanted, failure string
		serveState, lockAudio bool
		key                   esphome.PSK
		storeErr              error
	}{
		{"no audio hardware", "dev.16", "", true, false, key, nil},
		{"speaker state blocked", "dev.16", "", true, true, key, nil},
		{"unreadable revision state", "dev.16", "revision_state_unavailable", true, false, key, errors.New("not safe to log")},
		{"authenticated listener without firmware management", "dev.16", "firmware_management_unavailable", false, false, key, nil},
		{"wrong version", "dev.15", "firmware_version_mismatch", true, false, key, nil},
		{"wrong key", "dev.16", "management_handshake_failed", true, false, otherKey, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := newManagement(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			m.wifi, _, _ = testWiFiManager(t)
			d := &biscuitControls{management: m}
			if tc.lockAudio {
				d.player = newSpeaker(&speakerPCM{})
				defer d.player.Close()
				d.player.volumeMu.Lock()
				defer d.player.volumeMu.Unlock()
			}
			if tc.serveState {
				d.updates = &linuxUpdates{
					client: linuxupdate.Client{Installed: linuxupdate.Manifest{Target: nativeab.Target, Revision: 108}},
					arm64:  firmwareProbeStore{err: tc.storeErr}, jobs: make(chan updateRequest, 1),
					displayVersion: "dev.16", state: api.UpdateStateResponse{Key: linuxUpdateKey, CurrentVersion: "dev.16"},
				}
			}
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() { done <- d.Serve(ctx, l, esphome.Info{Name: "native-test"}, key) }()
			t.Cleanup(func() { cancel(); l.Close(); <-done })
			var failure string
			if err := probeFirmwareState(ctx, l.Addr().String(), tc.key, tc.wanted); err != nil {
				failure = err.Error()
			}
			if failure != tc.failure {
				t.Fatalf("probe failure = %q; want %q", failure, tc.failure)
			}
		})
	}
}

// Exercise the production encrypted endpoint, including its combined listing
// and actual Action dispatch. Only the radio, network adapter and PCM are fake.
func TestLinuxManagementEncryptedAPI(t *testing.T) {
	m, err := newManagement(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m.wifi, _, _ = testWiFiManager(t)
	stop := startTestWiFiWorker(t, m.wifi)
	defer stop()
	c := Config{Schema: 1, Name: "management-test"}
	s := &settings{config: c, path: filepath.Join(t.TempDir(), "config.json")}
	p := newSpeaker(&speakerPCM{})
	defer p.Close()
	d := &biscuitControls{Proxy: bluetooth.New(managementRadio{}, bluetooth.Options{SaveEnabled: func(bool) error { return nil }}), player: p, music: newMusic(c, s, p), management: m}
	key, err := esphome.GeneratePSK()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- d.Serve(ctx, listener, esphome.Info{Name: c.Name}, key) }()
	t.Cleanup(func() { cancel(); listener.Close(); <-done })
	peer := newManagementPeer(t, listener.Addr().String(), key)
	peer.send(&api.HelloRequest{ClientInfo: "management-test", ApiVersionMajor: 1, ApiVersionMinor: 12})
	if _, ok := peer.receive().(*api.HelloResponse); !ok {
		t.Fatal("missing encrypted hello")
	}
	peer.send(&api.ListEntitiesRequest{})
	actions := map[string]uint32{}
	entities := map[string]uint32{}
listing:
	for {
		switch v := peer.receive().(type) {
		case *api.ListEntitiesServicesResponse:
			actions[v.Name] = v.Key
		case interface {
			GetObjectId() string
			GetKey() uint32
		}:
			entities[v.GetObjectId()] = v.GetKey()
		case *api.ListEntitiesDoneResponse:
			break listing
		}
	}
	if actions["wifi_cancel"] == 0 || entities["bluetooth_proxy"] == 0 || entities["sendspin"] == 0 || entities["wifi_ssid"] == 0 || entities["wifi_change_status"] == 0 {
		t.Fatalf("incomplete combined listing: actions=%v entities=%v", actions, entities)
	}
	call := func(name string, args ...*api.ExecuteServiceArgument) *api.ExecuteServiceResponse {
		t.Helper()
		peer.send(&api.ExecuteServiceRequest{Key: actions[name], CallId: 42, ReturnResponse: true, Args: args})
		for {
			if r, ok := peer.receive().(*api.ExecuteServiceResponse); ok {
				if r.CallId != 42 {
					t.Fatal("wrong action response")
				}
				return r
			}
		}
	}
	if actions["debug_ssh_open"] != 0 {
		if r := call("debug_ssh_open", &api.ExecuteServiceArgument{String_: "not a public key"}); r.Success || r.ErrorMessage != "provide one plain ssh-ed25519 public key" {
			t.Fatalf("invalid debug SSH key response: %v", r)
		}
		if r := call("debug_ssh_close"); !r.Success {
			t.Fatalf("closing an unopened debug SSH window: %v", r)
		}
	}
	if r := call("wifi_cancel"); r.Success {
		t.Fatal("accepted a missing transaction ID")
	}
	password := "synthetic-wifi-password"
	r := call("wifi_stage", &api.ExecuteServiceArgument{String_: "new-network"}, &api.ExecuteServiceArgument{String_: password})
	var transaction wifiStatus
	if !r.Success || json.Unmarshal(r.ResponseData, &transaction) != nil || transaction.ID == "" || strings.Contains(string(r.ResponseData), password) {
		t.Fatal("invalid or secret-bearing Wi-Fi response")
	}
	if r := call("wifi_confirm", &api.ExecuteServiceArgument{String_: "stale-id"}); r.Success {
		t.Fatal("confirmed a stale network transaction")
	}
	until := time.Now().Add(time.Second)
	for {
		r = call("wifi_status")
		if !r.Success || strings.Contains(string(r.ResponseData), password) {
			t.Fatal("Wi-Fi status failed or leaked password")
		}
		if json.Unmarshal(r.ResponseData, &transaction) == nil && transaction.State == "awaiting_confirmation" {
			break
		}
		if time.Now().After(until) {
			t.Fatal("candidate never became confirmable")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if r := call("wifi_confirm", &api.ExecuteServiceArgument{String_: transaction.ID}); !r.Success {
		t.Fatal("valid confirmation failed:", r.ErrorMessage)
	}
	stop()
	peer.send(&api.SubscribeStatesRequest{})
	for {
		if state, ok := peer.receive().(*api.TextSensorStateResponse); ok && state.Key == entities["wifi_change_status"] && state.State == "unavailable" {
			break
		}
	}
	peer.conn.Close()
	if err := d.Serve(ctx, listener, esphome.Info{Name: c.Name}, esphome.PSK{}); err == nil {
		t.Fatal("management endpoint accepted an unprovisioned key")
	}
}

func TestLinuxManagementWithoutOptionalServices(t *testing.T) {
	m, err := newManagement(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m.wifi, _, _ = testWiFiManager(t)
	p := newSpeaker(&speakerPCM{})
	defer p.Close()
	d := &biscuitControls{Proxy: bluetooth.New(managementRadio{}, bluetooth.Options{}), player: p, management: m}
	key, err := esphome.GeneratePSK()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- d.Serve(ctx, l, esphome.Info{Name: "starter-controls"}, key) }()
	t.Cleanup(func() { cancel(); _ = l.Close(); <-done })
	peer := newManagementPeer(t, l.Addr().String(), key)
	defer peer.conn.Close()
	peer.send(&api.HelloRequest{ClientInfo: "starter-controls", ApiVersionMajor: 1, ApiVersionMinor: 12})
	if _, ok := peer.receive().(*api.HelloResponse); !ok {
		t.Fatal("missing encrypted hello")
	}
	peer.send(&api.ListEntitiesRequest{})
	listed := map[string]bool{}
listing:
	for {
		switch v := peer.receive().(type) {
		case *api.ListEntitiesServicesResponse:
			listed[v.Name] = true
		case interface{ GetObjectId() string }:
			listed[v.GetObjectId()] = true
		case *api.ListEntitiesDoneResponse:
			break listing
		}
	}
	for _, want := range []string{"wifi_status", "wifi_stage", "wifi_ssid", "speaker_volume", "speaker_mute"} {
		if !listed[want] {
			t.Errorf("missing starter control %s", want)
		}
	}
	for name := range listed {
		if strings.HasPrefix(name, "sendspin") || strings.HasPrefix(name, "ssh_") || name == "bluetooth_proxy" {
			t.Errorf("listed unsupported control %s", name)
		}
	}
	// Cached commands for removed controls must not reach a missing worker.
	sshEnabledKey := (&esphome.Base{ObjectID: "ssh_enabled"}).Key()
	bluetoothKey := (&esphome.Base{ObjectID: "bluetooth_proxy"}).Key()
	legacyMusicURLKey := (&esphome.Base{ObjectID: "sendspin_url"}).Key()
	peer.send(&api.SwitchCommandRequest{Key: sshEnabledKey, State: true})
	peer.send(&api.SwitchCommandRequest{Key: bluetoothKey, State: true})
	peer.send(&api.SwitchCommandRequest{Key: musicKey, State: true})
	peer.send(&api.SwitchCommandRequest{Key: speakerMuteKey, State: true})
	peer.send(&api.SubscribeStatesRequest{})
	peer.send(&api.ExecuteServiceRequest{Key: (&esphome.Base{ObjectID: "action:ssh_status"}).Key(), CallId: 42, ReturnResponse: true})
	seenMute := false
	for {
		switch v := peer.receive().(type) {
		case *api.SwitchStateResponse:
			if v.Key == speakerMuteKey && v.State {
				seenMute = true
			}
			if v.Key == musicKey || v.Key == sshEnabledKey || v.Key == bluetoothKey {
				t.Fatal("published unsupported switch state")
			}
		case *api.TextStateResponse:
			if v.Key == legacyMusicURLKey {
				t.Fatal("published unsupported Sendspin URL")
			}
		case *api.ExecuteServiceResponse:
			if v.Success || v.CallId != 42 || !seenMute {
				t.Fatalf("unexpected stale SSH response or missing speaker mute: %v; mute=%v", v, seenMute)
			}
			return
		}
	}
}

type managementPeer struct {
	t      *testing.T
	conn   net.Conn
	tx, rx *noise.CipherState
}

func newManagementPeer(t *testing.T, address string, key esphome.PSK) *managementPeer {
	t.Helper()
	c, err := net.DialTimeout("tcp", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	p := &managementPeer{t: t, conn: c}
	p.writePacket(nil)
	p.readPacket() // server name/MAC announcement
	hs, err := noise.NewHandshakeState(noise.Config{CipherSuite: noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256), Pattern: noise.HandshakeNN, Initiator: true, Prologue: []byte("NoiseAPIInit\x00\x00"), PresharedKey: key[:], PresharedKeyPlacement: 0})
	if err != nil {
		t.Fatal(err)
	}
	b, _, _, err := hs.WriteMessage([]byte{0}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.writePacket(b)
	b = p.readPacket()
	if len(b) == 0 || b[0] != 0 {
		t.Fatal("Noise handshake rejected")
	}
	_, p.tx, p.rx, err = hs.ReadMessage(nil, b[1:])
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *managementPeer) writePacket(b []byte) {
	p.t.Helper()
	p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := p.conn.Write(append([]byte{1, byte(len(b) >> 8), byte(len(b))}, b...)); err != nil {
		p.t.Fatal(err)
	}
}

func (p *managementPeer) readPacket() []byte {
	p.t.Helper()
	p.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var h [3]byte
	if _, err := io.ReadFull(p.conn, h[:]); err != nil {
		p.t.Fatal(err)
	}
	if h[0] != 1 {
		p.t.Fatal("expected Noise packet")
	}
	b := make([]byte, binary.BigEndian.Uint16(h[1:]))
	if _, err := io.ReadFull(p.conn, b); err != nil {
		p.t.Fatal(err)
	}
	return b
}

func (p *managementPeer) send(msg proto.Message) {
	p.t.Helper()
	info, ok := esphome.Lookup(msg)
	if !ok {
		p.t.Fatal("unknown message")
	}
	b, err := proto.Marshal(msg)
	if err != nil {
		p.t.Fatal(err)
	}
	frame := binary.BigEndian.AppendUint16(nil, uint16(info.ID))
	frame = binary.BigEndian.AppendUint16(frame, uint16(len(b)))
	frame, err = p.tx.Encrypt(nil, nil, append(frame, b...))
	if err != nil {
		p.t.Fatal(err)
	}
	p.writePacket(frame)
}

func (p *managementPeer) receive() proto.Message {
	p.t.Helper()
	b, err := p.rx.Decrypt(nil, nil, p.readPacket())
	if err != nil || len(b) < 4 || int(binary.BigEndian.Uint16(b[2:4])) != len(b)-4 {
		p.t.Fatal("invalid encrypted message", err)
	}
	msg, ok := esphome.NewMessage(uint32(binary.BigEndian.Uint16(b[:2])))
	if !ok || proto.Unmarshal(b[4:], msg) != nil {
		p.t.Fatal("invalid API message")
	}
	return msg
}
