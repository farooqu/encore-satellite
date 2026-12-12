package incubator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/farooqu/encore-satellite/core/audio"
	"github.com/farooqu/encore-satellite/core/session"
)

func TestNativeCallWatchdog(t *testing.T) {
	for _, scenario := range []string{"silent peer", "text only", "blocked playback", "slow reply", "stalled processing", "disconnect during processing"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &heldRelayPlayback{started: make(chan struct{}), cancelled: make(chan struct{}), played: make(chan int16, 1)}
				e := session.New(p)
				s := &Server{Engine: e}
				conn, peer := net.Pipe()
				defer peer.Close()
				defer conn.Close()
				defer func() { e.Disconnect(e.Snapshot().Generation, "test_cleanup") }()
				started := time.Now()
				_ = peer.SetDeadline(started.Add(90 * time.Second))
				go func() { _ = s.serveConn(context.Background(), conn) }()
				receive := func(want byte) []byte {
					t.Helper()
					kind, body, err := readFrame(peer)
					if err != nil || kind != want {
						t.Fatalf("frame = %#x, %s, %v; want %#x", kind, body, err, want)
					}
					return body
				}
				receive(0x01)
				if err := e.StartManual(); err != nil {
					t.Fatal(err)
				}
				receive(0x02)
				sendEvent := func(body string) {
					t.Helper()
					if err := writeFrame(peer, 0x12, []byte(body)); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
				}
				wantTimeout := 30 * time.Second
				switch scenario {
				case "slow reply", "stalled processing", "disconnect during processing":
					sendEvent(`{"type":"listening"}`)
					time.Sleep(12646 * time.Millisecond)
					sendEvent(`{"type":"processing"}`)
					if scenario == "disconnect during processing" {
						_ = peer.Close()
						synctest.Wait()
						if st := e.Snapshot(); st.Connected || st.Active || st.InputOpen || st.Reason != "connection_closed" {
							t.Fatalf("EOF did not immediately end processing: %+v", st)
						}
						return
					}
					time.Sleep(22 * time.Second)
					synctest.Wait()
					if st := e.Snapshot(); !st.Active || st.Phase != "working" {
						t.Fatalf("call did not survive the original deadline: %+v", st)
					}
					if scenario == "slow reply" {
						sendEvent(`{"type":"recognized"}`) // +34.646 s, past the start deadline.
						time.Sleep(21 * time.Second)       // Past the processing deadline.
						sendEvent(`{"type":"responding"}`)
						time.Sleep(17 * time.Second) // Past the recognized deadline.
						if err := writeFrame(peer, 0x10, []byte{37, 0}); err != nil {
							t.Fatal(err)
						}
						if err := writeFrame(peer, 0x11, nil); err != nil {
							t.Fatal(err)
						}
						receive(0x06) // PLAYBACK_DRAINED
						if got := <-p.played; got != 37 {
							t.Fatalf("speaker received %d, want 37", got)
						}
						if err := writeFrame(peer, 0x13, []byte(`{"reason":"done"}`)); err != nil {
							t.Fatal(err)
						}
						synctest.Wait()
						if st := e.Snapshot(); !st.Connected || st.Active || st.Reason != "done" {
							t.Fatalf("slow reply did not finish on the same connection: %+v", st)
						}
						return
					}
					sendEvent(`{"type":"processing","data":{"speaker":"unknown"}}`)
					wantTimeout = 42646 * time.Millisecond
				default:
					time.Sleep(29 * time.Second)
					if err := s.Capture(audio.Frame{Samples: []int16{513}}); err != nil {
						t.Fatal(err)
					}
					if got := string(receive(0x03)); got != "\x01\x02" {
						t.Fatalf("live PCM before expiry = %x", got)
					}
					if scenario != "silent peer" {
						sendEvent(`{"type":"listening"}`)
						sendEvent(`{"type":"responding"}`) // The app may skip a milestone.
						wantTimeout = 59 * time.Second
					}
					if scenario == "text only" {
						time.Sleep(28 * time.Second)
						sendEvent(`{"type":"recognized"}`) // Out of order, and never seen before.
						sendEvent(`{"type":"responding"}`) // Duplicate.
						sendEvent(`{"type":"reply_chunk","data":{"text":"no audio yet"}}`)
					}
					if scenario == "blocked playback" {
						if err := writeFrame(peer, 0x10, []byte{1, 0}); err != nil {
							t.Fatal(err)
						}
						<-p.started
					}
				}
				body := receive(0x04)
				if got := time.Since(started); got != wantTimeout {
					t.Fatalf("CALL_END after %v, want %v", got, wantTimeout)
				}
				var end struct{ Reason string }
				if err := json.Unmarshal(body, &end); err != nil || end.Reason != "timeout" {
					t.Fatalf("CALL_END = %s, %v; want timeout", body, err)
				}
				if err := s.Capture(audio.Frame{Samples: []int16{-513}, Sequence: 1, CapturedAt: time.Second}); err != nil {
					t.Fatal(err)
				}
				if kind, _, err := readFrame(peer); !errors.Is(err, io.EOF) {
					t.Fatalf("expired voice socket did not close: frame=%#x err=%v", kind, err)
				}
				synctest.Wait()
				if st := e.Snapshot(); st.InputOpen || st.Connected {
					t.Fatalf("expired call retained capture: %+v", st)
				}
				if scenario == "blocked playback" {
					select {
					case <-p.cancelled:
					default:
						t.Fatal("watchdog did not cancel blocked playback")
					}
				}
			})
		})
	}
}
