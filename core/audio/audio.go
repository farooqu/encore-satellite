// Package audio defines the host PCM contract.
package audio

import (
	"context"
	"errors"
	"time"
)

const (
	SampleRate     = 16000
	MaxSamples     = 1024 // At most 64 ms per mono PCM16 block.
	PreRollSamples = 3 * SampleRate / 2
)

// Frame is a host-owned capture block. Samples are copied before retention.
// CapturedAt is monotonic time since capture opened, not a wall-clock timestamp.
// A host must flag dropped samples, route changes and restarts of live capture.
// A privacy pause that has already fenced all capture is not a discontinuity.
type Frame struct {
	Samples       []int16
	AECSamples    []int16 // Optional, sample-aligned with Samples on the same clock.
	Sequence      uint64
	CapturedAt    time.Duration
	Discontinuity bool
}

func (f Frame) Validate() error {
	if len(f.Samples) == 0 || len(f.Samples) > MaxSamples || f.CapturedAt < 0 {
		return errors.New("audio: expected 1..1024 mono PCM16 samples and nonnegative capture time")
	}
	if f.AECSamples != nil && len(f.AECSamples) != len(f.Samples) {
		return errors.New("audio: AEC length must match primary capture")
	}
	return nil
}

// Playback is implemented by the host, not a backend. Write applies bounded
// backpressure. Drain returns only after physical playback, never socket receipt
// or queue acceptance. Both operations must honor cancellation. Flush must
// promptly silence and invalidate in-flight writes, is concurrent-safe, and must
// not wait for network I/O. A new write with a cancelled context must not play.
type Playback interface {
	Write(context.Context, []int16) error
	Drain(context.Context) error
	Flush()
}

// RatePlayback adds optional mono PCM16 output rates to the 16 kHz contract.
// All rates share stream cancellation, drain and flush semantics.
type RatePlayback interface {
	Playback
	SupportsRate(rate int) bool
	WriteAtRate(context.Context, int, []int16) error
}

// PlaybackStream is implemented by outputs that can invalidate a whole stream
// even when no Write or Drain is in progress. StreamContext must not block on
// output. Use the child for the source, Writes and Drain; cancel its parent at
// the end of the stream.
type PlaybackStream interface {
	StreamContext(context.Context) context.Context
}

var (
	ErrPlaybackUnderrun    = errors.New("audio: playback underrun")
	ErrPlaybackInterrupted = errors.New("audio: playback interrupted")
)

// PreRoll shares one ring cursor across both capture paths.
type PreRoll struct {
	samples [PreRollSamples]int16
	aec     *[PreRollSamples]int16
	n, next int
}

// Add accepts a validated frame. Single-path blocks double as AEC if mixed
// with paired blocks, without a second ring for single-path hosts.
func (p *PreRoll) Add(f Frame) {
	if f.AECSamples != nil && p.aec == nil {
		p.aec = new(p.samples)
	}
	for i, s := range f.Samples {
		p.samples[p.next] = s
		if p.aec != nil {
			if f.AECSamples != nil {
				s = f.AECSamples[i]
			}
			p.aec[p.next] = s
		}
		p.next = (p.next + 1) % PreRollSamples
		if p.n < PreRollSamples {
			p.n++
		}
	}
}

func (p *PreRoll) Snapshot() (primary, aec []int16) {
	primary = make([]int16, p.n)
	if p.aec != nil {
		aec = make([]int16, p.n)
	}
	start := (p.next - p.n + PreRollSamples) % PreRollSamples
	for i := range primary {
		idx := (start + i) % PreRollSamples
		primary[i] = p.samples[idx]
		if aec != nil {
			aec[i] = p.aec[idx]
		}
	}
	return primary, aec
}

func (p *PreRoll) Clear() {
	if p.aec != nil {
		clear(p.aec[:])
	}
	*p = PreRoll{}
}
