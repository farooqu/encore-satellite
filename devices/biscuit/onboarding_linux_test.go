package biscuit

import (
	"context"
	"encoding/binary"
	"io/fs"
	"testing"
	"testing/synctest"
	"time"
)

func TestSetupClipsAreBoundedStandalonePCM(t *testing.T) {
	for _, cue := range []setupCue{improvReady, wifiConnected, haReady, pairingOpen, pairingComplete, wifiFailed, appFailed, pairingTimeout} {
		t.Run(string(cue), func(t *testing.T) {
			wav, err := fs.ReadFile(onboardingClips, "onboarding/"+string(cue)+".wav")
			if err != nil {
				t.Fatal(err)
			}
			if len(wav) < 44 || string(wav[8:16]) != "WAVEfmt " ||
				binary.LittleEndian.Uint32(wav[16:]) != 16 || binary.LittleEndian.Uint32(wav[20:]) != 0x00010001 ||
				binary.LittleEndian.Uint32(wav[24:]) != 16000 || binary.LittleEndian.Uint32(wav[32:]) != 0x00100002 ||
				string(wav[36:40]) != "data" || int(binary.LittleEndian.Uint32(wav[40:])) != len(wav)-44 || len(wav)%2 != 0 {
				t.Fatal("not canonical 16 kHz mono PCM16")
			}
			total, audible := 0, false
			err = cue.stream(t.Context(), func(block []int16) error {
				total += len(block)
				for _, sample := range block {
					audible = audible || sample > 300 || sample < -300
				}
				return nil
			})
			if err != nil || !audible || total != (len(wav)-44)/2 || total >= int(setupSpeechLimit/time.Second)*16000 {
				t.Fatalf("clip not playable within setup speech budget: samples=%d audible=%t err=%v", total, audible, err)
			}
		})
	}
}

func TestSetupSpeechDoesNotDelayNextTransition(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := &setupFeedback{wake: make(chan struct{}, 1)}
		started := make(chan setupCue, 2)
		go f.speak(ctx, func(clipCtx context.Context, cue setupCue) error {
			started <- cue
			<-clipCtx.Done()
			return clipCtx.Err()
		})
		f.emit(haReady)
		if got := <-started; got != haReady {
			t.Fatalf("first cue = %q", got)
		}
		f.emit(haWorking)
		synctest.Wait()
		if len(started) != 0 || f.speech.cue != haReady {
			t.Fatal("visual cue replaced the current spoken cue")
		}
		before := time.Now()
		f.emit(pairingOpen)
		if got := <-started; got != pairingOpen || time.Since(before) != 0 {
			t.Fatalf("Action waited for stale speech: %q after %s", got, time.Since(before))
		}
	})
}

func TestSetupRingDistinguishesActionWorkAndAppWait(t *testing.T) {
	start := time.Now()
	options := RingOptions{Brightness: 50}
	count := func(frame [36]byte, channel int) int {
		n := 0
		for i := range 12 {
			if frame[3*i+channel] != 0 {
				n++
			}
		}
		return n
	}
	frame := func(cue setupCue, age time.Duration, muted bool) [36]byte {
		return (setupEvent{cue, start}).frame(start.Add(age), muted, options)
	}
	wifi, ha := frame(improvReady, 0, false), frame(haReady, 0, false)
	for i := range 12 {
		b, g := wifi[3*i:3*i+3], ha[3*i:3*i+3]
		if i == 7 || i == 8 {
			if b[0] != 0 || b[2] <= b[1] || g[2] != 0 || g[0] <= g[1] || g[1] == 0 {
				t.Fatalf("segment %d: want blue Wi-Fi and gold HA, got %v and %v", i, b, g)
			}
		} else if b[0]|b[1]|b[2]|g[0]|g[1]|g[2] != 0 {
			t.Fatalf("segment %d: only the LEDs beside Action should be lit", i)
		}
	}
	if frame(improvExpired, 0, false) != wifi || frame(pairingTimeout, setupFlash, false) != ha {
		t.Fatal("expiry must return to the matching Action cue")
	}
	for _, cue := range []setupCue{improvOpen, pairingOpen} {
		dim, bright := frame(cue, 0, false), frame(cue, 1400*time.Millisecond, false)
		for i := range 12 {
			if dim[3*i] != dim[0] || dim[3*i+2] != dim[2] || bright[3*i] != bright[0] || bright[3*i+2] != bright[2] {
				t.Fatalf("%s did not pulse the whole ring together", cue)
			}
		}
		if dim == bright || dim == ([36]byte{}) {
			t.Fatalf("%s failed to pulse above a dim background", cue)
		}
	}
	for _, item := range []struct {
		cue     setupCue
		age     time.Duration
		channel int
	}{{improvJoining, 0, 2}, {haWorking, 0, 0}, {wifiConnected, setupFlash, 0}} {
		a, b := frame(item.cue, item.age, false), frame(item.cue, item.age+200*time.Millisecond, false)
		c := item.channel
		if count(a, c) != 12 || a == b || a[c] == a[9+c] {
			t.Fatalf("%s must move a brighter arc above a dim full ring", item.cue)
		}
	}
	if green := frame(wifiConnected, setupFlash/4, false); count(green, 1) != 7 || count(green, 0) != 0 || count(green, 2) != 0 {
		t.Fatal("Wi-Fi success did not display a green sweep")
	}
	for _, cue := range []setupCue{wifiFailed, pairingTimeout, appFailed} {
		fault := frame(cue, 0, false)
		if count(fault, 0) != 6 || count(fault, 1) != 0 || count(fault, 2) != 0 {
			t.Fatalf("%q should show a red half-ring", cue)
		}
	}
	if got := frame(wifiFailed, setupFlash, false); got != frame(improvOpen, setupFlash, false) {
		t.Fatal("Wi-Fi failure did not return to the open app window")
	}
	options.ReducedMotion = true
	if a, b := frame(haWorking, 0, false), frame(haWorking, 200*time.Millisecond, false); a != b || count(a, 0) != 12 || a[0] != a[9] {
		t.Fatal("reduced motion should show a steady dim working ring")
	}
	muted := frame(improvReady, 0, true)
	if count(muted, 0) != 12 || count(muted, 1) != 0 || count(muted, 2) != 0 {
		t.Fatal("mute is not steady full red")
	}
	for _, cue := range []setupCue{wifiConnected, pairingOpen, pairingComplete, wifiFailed, pairingTimeout, appFailed} {
		if frame(cue, 0, true) != muted || frame(cue, setupFlash, true) != muted {
			t.Fatalf("%q obscured mic mute", cue)
		}
	}
}
