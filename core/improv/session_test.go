package improv_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/farooqu/encore-satellite/core/improv"
)

func TestDeviceInfoCapabilityMatchesRPC(t *testing.T) {
	for _, name := range []string{"", "kitchen-dot"} {
		options := improv.Options{Name: name, Authorize: make(chan struct{}), Join: func(context.Context, improv.WiFi) (string, error) {
			t.Fatal("device-info request attempted to join Wi-Fi")
			return "", nil
		}}
		writes := make(chan improv.Write, 1)
		writes <- improv.Write{Data: (improv.Frame{Command: improv.CmdDeviceInfo}).Bytes()}
		close(writes)
		var result []byte
		var lastError improv.Error
		_, err := improv.Run(t.Context(), options, writes, func(uuid string, value []byte) {
			switch uuid {
			case improv.RPCResultUUID:
				result = value
			case improv.ErrorUUID:
				lastError = improv.Error(value[0])
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		if name == "" {
			if options.Capabilities() != 0 || result != nil || lastError != improv.ErrUnknownCommand {
				t.Fatalf("device info exposed without identity: %v, %x, %v", options.Capabilities(), result, lastError)
			}
		} else if options.Capabilities() != improv.CanDeviceInfo || !bytes.Contains(result, []byte(name)) || lastError != improv.ErrNone {
			t.Fatalf("device info not exposed with identity: %v, %x, %v", options.Capabilities(), result, lastError)
		}
	}
}

func TestPhysicalAuthorizationFragmentedWiFiAndRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		auth := make(chan struct{}, 1)
		writes := make(chan improv.Write, 8)
		type value struct {
			uuid string
			data []byte
		}
		updates := make(chan value, 32)
		done := make(chan error, 1)
		attempts := 0
		var diagnostics []string
		go func() {
			peer, err := improv.Run(ctx, improv.Options{Authorize: auth, Report: func(event string) {
				diagnostics = append(diagnostics, event)
			}, Join: func(ctx context.Context, wifi improv.WiFi) (string, error) {
				if wifi.SSID != "asymmetric network" || wifi.Passphrase != "secret passphrase" {
					t.Error("credentials changed in transit")
				}
				attempts++
				if attempts == 1 {
					return "", errors.New("association failed")
				}
				return "http://192.0.2.23/", nil
			}}, writes, func(uuid string, b []byte) { updates <- value{uuid, append([]byte(nil), b...)} })
			if err == nil && peer != "retry" {
				t.Errorf("successful Wi-Fi RPC came from %q, want retry", peer)
			}
			done <- err
		}()
		next := func(uuid string, expected []byte) {
			t.Helper()
			for {
				v := <-updates
				if v.uuid == uuid {
					if !bytes.Equal(v.data, expected) {
						t.Fatalf("%s: got %x, want %x", uuid, v.data, expected)
					}
					return
				}
			}
		}
		next(improv.StateUUID, []byte{1})
		frame := improv.WiFiFrame(improv.WiFi{SSID: "asymmetric network", Passphrase: "secret passphrase"})
		writes <- improv.Write{Data: frame}
		next(improv.ErrorUUID, []byte{0}) // Initial error clear.
		next(improv.ErrorUUID, []byte{0}) // Accepted frame, but not authorized.
		next(improv.ErrorUUID, []byte{4})
		if attempts != 0 {
			t.Fatal("joined before physical authorization")
		}
		auth <- struct{}{}
		next(improv.StateUUID, []byte{2})
		time.Sleep(time.Minute)
		next(improv.StateUUID, []byte{1})
		writes <- improv.Write{Data: frame}
		next(improv.ErrorUUID, []byte{0})
		next(improv.ErrorUUID, []byte{4})
		if attempts != 0 {
			t.Fatal("expired authorization permitted WiFi")
		}
		auth <- struct{}{}
		next(improv.StateUUID, []byte{2})
		writes <- improv.Write{Data: improv.WiFiFrame(improv.WiFi{SSID: strings.Repeat("s", 33)})}
		next(improv.ErrorUUID, []byte{0})
		next(improv.ErrorUUID, []byte{1})
		writes <- improv.Write{Peer: "other", Data: frame[:1]}
		writes <- improv.Write{Peer: "first", Data: frame[:1]}
		writes <- improv.Write{Peer: "first", Data: frame[1:9]}
		writes <- improv.Write{Peer: "first", Data: frame[9:]}
		next(improv.StateUUID, []byte{3})
		next(improv.ErrorUUID, []byte{3})
		next(improv.StateUUID, []byte{2})
		writes <- improv.Write{Peer: "retry", Data: frame}
		next(improv.StateUUID, []byte{3})
		next(improv.StateUUID, []byte{4})
		// Independently encoded wire response: command, length, URL length, URL, sum.
		result := []byte{1, 19, 18, 'h', 't', 't', 'p', ':', '/', '/', '1', '9', '2', '.', '0', '.', '2', '.', '2', '3', '/'}
		var sum byte
		for _, b := range result {
			sum += b
		}
		result = append(result, sum)
		next(improv.RPCResultUUID, result)
		if attempts != 2 {
			t.Fatalf("join attempts=%d", attempts)
		}
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("result window not retained")
		default:
		}
		time.Sleep(10 * time.Second)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		// This allowlist also rejects accidental logging of the credentials,
		// peer, join error, or result URL used by this test.
		want := []string{"waiting_for_action", "wifi_settings_unauthorized", "authorization_opened", "authorization_expired",
			"wifi_settings_unauthorized", "authorization_opened", "wifi_settings_invalid", "wifi_settings_accepted",
			"wifi_join_failed", "wifi_settings_accepted", "wifi_join_succeeded"}
		if !slices.Equal(diagnostics, want) {
			t.Fatalf("Improv diagnostic stages = %q, want %q", diagnostics, want)
		}
	})
}

func TestClosedAuthorizationDoesNotAuthorizeAndCallerCanCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		defer cancel()
		auth := make(chan struct{})
		close(auth)
		writes := make(chan improv.Write, 1)
		writes <- improv.Write{Data: improv.WiFiFrame(improv.WiFi{SSID: "network"})}
		var unauthorized bool
		_, err := improv.Run(ctx, improv.Options{Authorize: auth, Join: func(context.Context, improv.WiFi) (string, error) {
			t.Error("closed channel authorized WiFi")
			return "", nil
		}}, writes, func(uuid string, b []byte) {
			if uuid == improv.ErrorUUID && bytes.Equal(b, []byte{4}) {
				unauthorized = true
			}
		})
		if !unauthorized || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("unauthorized=%v error=%v", unauthorized, err)
		}
	})
}

func TestHealthyUserWaitingIsUnlimitedButHealthFailureStopsOffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failure := errors.New("transport or button lost")
		checks := 0
		start := time.Now()
		_, err := improv.Run(context.Background(), improv.Options{
			Authorize: make(chan struct{}),
			Join: func(context.Context, improv.WiFi) (string, error) {
				t.Fatal("joined without user credentials")
				return "", nil
			},
			Health: func() error {
				checks++
				if time.Since(start) >= 24*time.Hour {
					return failure
				}
				return nil
			},
		}, make(chan improv.Write), func(string, []byte) {})
		if !errors.Is(err, failure) || checks < 86400 {
			t.Fatalf("checks=%d err=%v", checks, err)
		}
	})
}

func TestJoinHeartbeatsUntilDeadlineAndWaitsForCleanupBeforeRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		auth := make(chan struct{}, 1)
		writes := make(chan improv.Write, 1)
		auth <- struct{}{}
		checks, attempts := 0, 0
		cleaned, deadlineReported := false, false
		_, err := improv.Run(ctx, improv.Options{
			Authorize: auth,
			Health:    func() error { checks++; return nil },
			Report:    func(event string) { deadlineReported = deadlineReported || event == "wifi_join_timeout" },
			Join: func(ctx context.Context, _ improv.WiFi) (string, error) {
				attempts++
				<-ctx.Done()
				time.Sleep(2 * time.Second) // Supplicant cleanup must finish first.
				cleaned = true
				return "", ctx.Err()
			},
		}, writes, func(uuid string, b []byte) {
			if uuid == improv.StateUUID && bytes.Equal(b, []byte{byte(improv.Authorized)}) && attempts == 0 {
				writes <- improv.Write{Data: improv.WiFiFrame(improv.WiFi{SSID: "network", Passphrase: "password"})}
			}
			if uuid == improv.ErrorUUID && bytes.Equal(b, []byte{byte(improv.ErrUnableToConnect)}) {
				if !cleaned {
					t.Error("retry before candidate cleanup finished")
				}
				cancel()
			}
		})
		if !errors.Is(err, context.Canceled) || checks < 79 || attempts != 1 || !deadlineReported {
			t.Fatalf("checks=%d attempts=%d deadlineReported=%v err=%v", checks, attempts, deadlineReported, err)
		}
	})
}
