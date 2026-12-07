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
	SupportsVoice48k() bool
	WriteVoice(pcm []byte, rate int32, epoch int64) bool
	DrainVoice(epoch int64) bool
	FlushVoice(epoch int64)
}

type Playback struct {
	speaker Speaker
	epoch   atomic.Int64
}

type playback48k struct{ *Playback }

func NewPlayback(s Speaker) audio.Playback {
	p := &Playback{speaker: s}
	if s.SupportsVoice48k() {
		return playback48k{p}
	}
	return p
}

func (p playback48k) Write48k(ctx context.Context, samples []int16) error {
	return p.write(ctx, samples, 48000)
}

func (p *Playback) Write(ctx context.Context, samples []int16) error {
	return p.write(ctx, samples, audio.SampleRate)
}

func (p *Playback) write(ctx context.Context, samples []int16, rate int32) error {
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
	if !p.speaker.WriteVoice(pcm, rate, epoch) {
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
