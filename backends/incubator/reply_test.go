package incubator_test

import (
	"context"
	"encoding/binary"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/farooqu/encore-satellite/backends/incubator"
	"github.com/farooqu/encore-satellite/core/audio"
	"github.com/farooqu/encore-satellite/core/session"
	"github.com/farooqu/encore-satellite/core/wake"
)

type purgeSpeaker struct {
	speaker
	blockWrite, blockDrain   bool
	blocked, purging, purged chan struct{}
	purgeErr                 error
}

func (p *purgeSpeaker) Write(ctx context.Context, pcm []int16) error {
	if p.blockWrite && pcm[0] == 1 {
		close(p.blocked)
		<-ctx.Done()
		return ctx.Err()
	}
	return p.speaker.Write(ctx, pcm)
}

func (p *purgeSpeaker) Drain(ctx context.Context) error {
	if p.blockDrain {
		p.blockDrain = false // only the serial reply playback worker calls Drain
		close(p.blocked)
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (p *purgeSpeaker) Flush() {
	p.mu.Lock()
	p.pcm = nil
	p.mu.Unlock()
}

func (p *purgeSpeaker) WaitPlaybackPurge(ctx context.Context) error {
	close(p.purging)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.purged:
		return p.purgeErr
	}
}

func TestReplyAbortDuringWriteAndDrain(t *testing.T) {
	for _, mode := range []string{"write", "drain", "already drained", "stop", "spoken stop", "mute", "purge failure"} {
		t.Run(mode, func(t *testing.T) {
			p := &purgeSpeaker{blockWrite: mode == "write", blockDrain: mode != "write" && mode != "already drained",
				blocked: make(chan struct{}), purging: make(chan struct{}), purged: make(chan struct{})}
			if mode == "purge failure" {
				p.purgeErr = context.Canceled
			}
			s := &incubator.Server{Engine: session.New(p), CallAEC: true, Name: "test", MAC: "02:00:00:00:00:01"}
			c := connect(t, serveTest(t, s))
			if object(t, receive(t, c, 0x01))["reply_abort"] != true {
				t.Fatal("missing reply abort capability")
			}
			if err := s.Engine.StartManual(); err != nil {
				t.Fatal(err)
			}
			receive(t, c, 0x02)
			send(t, c, 0x12, []byte(`{"type":"listening"}`))
			send(t, c, 0x12, []byte(`{"type":"responding"}`))
			if mode == "already drained" {
				// Deployed VI drains an untagged cue before starting a tagged reply.
				send(t, c, 0x10, []byte{10, 0})
				send(t, c, 0x11, nil)
				receive(t, c, 0x06)
			}
			one, two := binary.BigEndian.AppendUint32(nil, 1), binary.BigEndian.AppendUint32(nil, 2)
			send(t, c, 0x16, one)
			send(t, c, 0x17, append(slices.Clone(one), 1, 0))
			send(t, c, 0x18, one)
			if mode == "already drained" {
				if got := receive(t, c, 0x0D); !slices.Equal(got, one) {
					t.Fatal(got)
				}
				p.mu.Lock()
				got := slices.Clone(p.pcm)
				p.mu.Unlock()
				if !slices.Equal(got, []int16{10, 1}) {
					t.Fatalf("cue and first tagged reply played %v", got)
				}
			} else {
				select {
				case <-p.blocked:
				case <-time.After(time.Second):
					t.Fatal("reply did not block at playback")
				}
			}
			send(t, c, 0x19, one)
			select {
			case <-p.purging:
			case <-time.After(time.Second):
				t.Fatal("abort blocked behind playback")
			}
			switch mode {
			case "stop", "spoken stop", "mute":
				var err error
				switch mode {
				case "stop":
					err = s.Engine.Stop()
				case "spoken stop":
					err = s.Engine.WakeFor(s.Engine.Snapshot().Generation, wake.Detection{Word: "stop"})
				case "mute":
					s.Engine.SetMuted(true)
				}
				if err != nil {
					t.Fatal(err)
				}
				if object(t, receive(t, c, 0x04))["reason"] != "cancelled" {
					t.Fatal("explicit cancellation did not end the call")
				}
				fallthrough
			case "purge failure":
				close(p.purged)
				var b [1]byte
				_ = c.SetReadDeadline(time.Now().Add(time.Second))
				if _, err := c.Read(b[:]); err != io.EOF {
					t.Fatalf("got %v, want EOF without flush ACK", err)
				}
				return
			}
			// Capture remains live while there is no flush acknowledgement.
			if err := s.Capture(audio.Frame{Samples: []int16{31}, CapturedAt: time.Millisecond}); err != nil {
				t.Fatal(err)
			}
			if got := receive(t, c, 0x08); !slices.Equal(got, []byte{31, 0}) {
				t.Fatal(got)
			}
			receive(t, c, 0x03)
			close(p.purged)
			if got := receive(t, c, 0x0E); !slices.Equal(got, one) {
				t.Fatal(got)
			}
			send(t, c, 0x12, []byte(`{"type":"listening"}`))
			send(t, c, 0x12, []byte(`{"type":"processing"}`))
			send(t, c, 0x12, []byte(`{"type":"responding"}`))
			send(t, c, 0x16, two)
			send(t, c, 0x17, append(slices.Clone(one), 99, 0))
			send(t, c, 0x18, one)
			send(t, c, 0x17, append(slices.Clone(two), 7, 0))
			send(t, c, 0x18, two)
			if got := receive(t, c, 0x0D); !slices.Equal(got, two) {
				t.Fatal(got)
			}
			if mode == "already drained" {
				// A later turn can fall back to untagged PCM on the same link.
				send(t, c, 0x13, []byte(`{"reason":"done","listen":true}`))
				if got := object(t, receive(t, c, 0x02))["wake_word"]; got != "follow_up" {
					t.Fatal(got)
				}
				send(t, c, 0x12, []byte(`{"type":"listening"}`))
				send(t, c, 0x10, []byte{22, 255})
				send(t, c, 0x11, nil)
				receive(t, c, 0x06)
			}
			want := []int16{7}
			if mode == "already drained" {
				want = append(want, -234)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if !slices.Equal(p.pcm, want) {
				t.Fatalf("played %v, want %v", p.pcm, want)
			}
		})
	}
}
