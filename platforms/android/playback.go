// Package android adapts the shared voice playback contract to the native host.
package android

import (
	"context"
	"encoding/binary"
	"errors"
	"sync/atomic"

	"github.com/farooqu/encore-satellite/core/audio"
)

// Speaker is implemented by Android AudioTrack. Epoch fencing prevents a write
// already crossing JNI from resuming after a concurrent stop or privacy action.
type Speaker interface {
	SupportsVoiceRate(rate int32) bool
	WriteVoice(pcm []byte, rate int32, epoch int64) bool
	DrainVoice(epoch int64) bool
	FlushVoice(epoch int64)
}

type Playback struct {
	speaker Speaker
	epoch   atomic.Int64
	rate24  bool
	rate48  bool
}

func NewPlayback(s Speaker) *Playback {
	return &Playback{speaker: s, rate24: s.SupportsVoiceRate(24000), rate48: s.SupportsVoiceRate(48000)}
}

func (p *Playback) SupportsRate(rate int) bool {
	return rate == audio.SampleRate || (rate == 24000 && p.rate24) || (rate == 48000 && p.rate48)
}

func (p *Playback) Write(ctx context.Context, samples []int16) error {
	return p.WriteAtRate(ctx, audio.SampleRate, samples)
}

func (p *Playback) WriteAtRate(ctx context.Context, rate int, samples []int16) error {
	if !p.SupportsRate(rate) {
		return errors.New("android: unsupported voice sample rate")
	}
	// Bind the epoch before checking cancellation so a concurrent cancel+Flush
	// cannot admit old work with the new epoch at the native equality fence.
	epoch := p.epoch.Load()
	if err := ctx.Err(); err != nil {
		return err
	}
	pcm := make([]byte, len(samples)*2)
	for i, v := range samples {
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(v))
	}
	if !p.speaker.WriteVoice(pcm, int32(rate), epoch) {
		return errors.New("android: voice write stopped")
	}
	return ctx.Err()
}

func (p *Playback) Drain(ctx context.Context) error {
	// Use the same epoch-before-cancellation admission order as Write.
	epoch := p.epoch.Load()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !p.speaker.DrainVoice(epoch) {
		return errors.New("android: voice drain stopped")
	}
	return ctx.Err()
}

func (p *Playback) Flush() { p.speaker.FlushVoice(p.epoch.Add(1)) }
