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
)

type purgeSpeaker struct {
	speaker
	blockWrite, blockDrain   bool
	blocked, purging, purged chan struct{}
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
		return nil
	}
}

func TestReplyAbortDuringWriteAndDrain(t *testing.T) {
	for _, mode := range []string{"write", "drain", "stop during purge"} {
		t.Run(mode, func(t *testing.T) {
			p := &purgeSpeaker{blockWrite: mode == "write", blockDrain: mode != "write",
				blocked: make(chan struct{}), purging: make(chan struct{}), purged: make(chan struct{})}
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
			one, two := binary.BigEndian.AppendUint32(nil, 1), binary.BigEndian.AppendUint32(nil, 2)
			send(t, c, 0x16, one)
			send(t, c, 0x17, append(slices.Clone(one), 1, 0))
			send(t, c, 0x18, one)
			select {
			case <-p.blocked:
			case <-time.After(time.Second):
				t.Fatal("reply did not block at playback")
			}
			send(t, c, 0x19, one)
			select {
			case <-p.purging:
			case <-time.After(time.Second):
				t.Fatal("abort blocked behind playback")
			}
			if mode == "stop during purge" {
				if err := s.Engine.Stop(); err != nil {
					t.Fatal(err)
				}
				if object(t, receive(t, c, 0x04))["reason"] != "cancelled" {
					t.Fatal("explicit Stop did not end the call")
				}
				close(p.purged)
				var b [1]byte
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
			send(t, c, 0x16, two)
			send(t, c, 0x17, append(slices.Clone(one), 99, 0))
			send(t, c, 0x18, one)
			send(t, c, 0x17, append(slices.Clone(two), 7, 0))
			send(t, c, 0x18, two)
			if got := receive(t, c, 0x0D); !slices.Equal(got, two) {
				t.Fatal(got)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if !slices.Equal(p.pcm, []int16{7}) {
				t.Fatal(p.pcm)
			}
		})
	}
}
