package biscuit

import (
	"context"
	"embed"
	"encoding/binary"
	"errors"
	"log"
	"math"
	"os"
	"sync"
	"time"

	"github.com/farooqu/encore-satellite/core/presentation"
	"github.com/farooqu/encore-satellite/platforms/linux/alsa"
)

//go:embed onboarding/*.wav
var onboardingClips embed.FS

type setupCue string

const (
	improvReady      setupCue = "improv-ready"
	improvOpen       setupCue = "improv-open"
	improvJoining    setupCue = "improv-joining"
	improvExpired    setupCue = "improv-expired"
	wifiConnected    setupCue = "wifi-connected"
	haReady          setupCue = "ha-ready"
	haWorking        setupCue = "ha-working"
	pairingOpen      setupCue = "pairing-open"
	pairingComplete  setupCue = "pairing-complete"
	wifiFailed       setupCue = "wifi-failed"
	appFailed        setupCue = "app-failed"
	pairingTimeout   setupCue = "pairing-timeout"
	setupFlash                = 2 * time.Second
	setupSpeechLimit          = 7 * time.Second
)

func (cue setupCue) stream(ctx context.Context, write func([]int16) error) error {
	wav, err := onboardingClips.ReadFile("onboarding/" + string(cue) + ".wav")
	if err != nil {
		return err
	}
	// The bundled renders have a canonical PCM16 mono 16 kHz WAV header.
	for pcm := wav[44:]; len(pcm) > 0; {
		if err = ctx.Err(); err != nil {
			return err
		}
		var samples [1024]int16
		n := min(len(samples), len(pcm)/2)
		for i := range n {
			samples[i] = int16(binary.LittleEndian.Uint16(pcm[2*i:]))
		}
		if err = write(samples[:n]); err != nil {
			return err
		}
		pcm = pcm[2*n:]
	}
	return nil
}

func openSpeakerPCM() (*alsa.Playback, error) {
	// Keep the wake threshold 5 ms below the refill target.
	return alsa.OpenPlayback(0, 23, alsa.Config{Channels: 2, Rate: 48000, Format: alsa.FormatS16_LE, Bits: 16, PeriodSize: speakerPeriodFrames, Periods: speakerPeriods, PlaybackWakeLead: speakerLeadFrames - 240})
}

// Before pairing there is no normal mixer or capture. Own only the speaker,
// and return it before the normal runtime opens ALSA.
func playSetupCue(ctx context.Context, cue setupCue) error {
	mixer, err := alsa.OpenMixer(0)
	if err != nil {
		return err
	}
	defer mixer.Close()
	defer mixer.SetEnum("Ext_Speaker_Amp_Switch", "Off")
	if err = configureMixer(mixer); err != nil {
		return err
	}
	pcm, err := openSpeakerPCM()
	if err != nil {
		return err
	}
	player := newSpeaker(pcm)
	defer player.Close()
	if err = mixer.SetEnum("Ext_Speaker_Amp_Switch", "On"); err != nil {
		return err
	}
	if err = cue.stream(ctx, func(p []int16) error { return player.Write(ctx, p) }); err != nil {
		return err
	}
	return player.Drain(ctx)
}

type setupEvent struct {
	cue setupCue
	at  time.Time
}

func (e setupEvent) frame(now time.Time, muted bool, options RingOptions) [36]byte {
	if muted {
		return RingFrame(presentation.State{Muted: true}, 0, 0, options)
	}
	var frame [36]byte
	_, cap := ringDrive(presentation.State{}, options)
	level := max(2, cap/4)
	age := max(0, now.Sub(e.at))
	blue, gold := [3]int{0, 1, 4}, [3]int{4, 3, 0}
	set := func(i, pwm int, color [3]int) {
		for channel, scale := range color {
			frame[3*i+channel] = byte(pwm * scale / 4)
		}
	}
	color := blue
	mode := e.cue
	switch e.cue {
	case haReady, haWorking, pairingOpen, pairingTimeout:
		color = gold
	}
	switch e.cue {
	case wifiConnected, pairingComplete:
		if age < setupFlash {
			count := 12
			if !options.ReducedMotion {
				count = min(12, 1+int(age/(setupFlash/24)))
			}
			for i := range count {
				set(i, level, [3]int{0, 4, 0})
			}
			return frame
		}
		if e.cue == pairingComplete {
			return frame
		}
		mode, color = haWorking, gold // Wi-Fi succeeded; now hand off to HA.
	case wifiFailed, pairingTimeout, appFailed:
		if age < setupFlash {
			for i := 3; i <= 8; i++ {
				set(i, level, [3]int{4, 0, 0})
			}
			return frame
		}
		switch e.cue {
		case wifiFailed:
			mode = improvOpen // Improv allows a retry in a renewed window.
		case pairingTimeout:
			mode = haReady
		case appFailed:
			return frame
		}
	}
	switch mode {
	case improvReady, improvExpired, haReady:
		// Bench sweep: segments 7 and 8 sit immediately beside Action.
		set(7, level, color)
		set(8, level, color)
	case improvJoining, haWorking, improvOpen, pairingOpen:
		dim := max(1, level/3)
		for i := range 12 {
			pwm := dim
			if !options.ReducedMotion {
				if mode == improvOpen || mode == pairingOpen {
					pwm += int(float64(level-dim) * (1 - math.Cos(2*math.Pi*float64(age%(2800*time.Millisecond))/float64(2800*time.Millisecond))) / 2)
				} else {
					offset := (i - int(age/(200*time.Millisecond))%12 + 12) % 12
					if offset < 3 {
						pwm += (level - dim) * (3 - offset) / 3
					}
				}
			}
			set(i, pwm, color)
		}
	}
	return frame
}

// A setup transition publishes the latest cue without waiting on ALSA or sysfs.
// A new cue cancels stale speech. The independent ring worker can show privacy
// or countdown changes even while the speaker is busy.
type setupFeedback struct {
	mu     sync.Mutex
	event  setupEvent
	speech setupEvent
	stop   context.CancelFunc
	wake   chan struct{}
}

func (f *setupFeedback) emit(cue setupCue) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.event = setupEvent{cue, time.Now()}
	switch cue {
	case improvOpen, improvJoining, improvExpired, haWorking:
		return // Visual transitions don't interrupt the spoken prompt.
	}
	f.speech = f.event
	if f.stop != nil {
		f.stop()
	}
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

func (f *setupFeedback) speak(ctx context.Context, play func(context.Context, setupCue) error) {
	var previous setupEvent
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.wake:
		}
		f.mu.Lock()
		e := f.speech
		if e == previous || ctx.Err() != nil {
			f.mu.Unlock()
			continue
		}
		previous = e
		clipCtx, stop := context.WithTimeout(ctx, setupSpeechLimit)
		f.stop = stop
		f.mu.Unlock()
		if err := play(clipCtx, e.cue); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("dot: setup speech %s: %v", e.cue, err)
		}
		stop()
	}
}

func startSetupFeedback(parent context.Context, muted func() bool) (*setupFeedback, func()) {
	ctx, cancel := context.WithCancel(parent)
	f := &setupFeedback{wake: make(chan struct{}, 1)}
	var workers sync.WaitGroup
	workers.Go(func() { f.speak(ctx, playSetupCue) })
	workers.Go(func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		ring := ringRenderer{write: writeScaledRing}
		options := RingOptions{Brightness: 50}
		if policy, err := loadRingSettings(ringSettingsPath); err == nil {
			options = policy.snapshot()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				f.mu.Lock()
				e := f.event
				f.mu.Unlock()
				if e.cue == "" {
					continue
				}
				if !ring.written {
					_ = os.WriteFile(ringPath+"boot_animation", []byte("0"), 0644)
				}
				if err := ring.writeFrame(e.frame(now, muted(), options)); err != nil {
					log.Printf("dot: setup ring: %v", err)
					return
				}
			}
		}
	})
	return f, sync.OnceFunc(func() { cancel(); workers.Wait() })
}

func writeScaledRing(frame []byte) error {
	return os.WriteFile(ringPath+"scaled_frame", scaledRingFrame(frame), 0644)
}

// Startup already failed. Allow the terminal cue to play before exiting; no
// setup, listener, or readiness transition waits for an announcement.
func reportSetupStartupFailure(ctx context.Context, muted func() bool) {
	ctx, cancel := context.WithTimeout(ctx, setupSpeechLimit)
	defer cancel()
	f, stop := startSetupFeedback(ctx, muted)
	defer stop()
	f.emit(appFailed)
	<-ctx.Done()
}
