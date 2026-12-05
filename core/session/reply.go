package session

import (
	"context"

	"github.com/farooqu/encore-satellite/core/audio"
)

func (e *Engine) SupportsReplyAbort() bool {
	_, ok := e.player.(audio.PlaybackPurge)
	return ok
}

func (e *Engine) BeginReply(generation uint64, id uint32) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation != e.generation || e.link == nil {
		return ErrStale
	}
	if e.cancelling {
		return nil // Keep the link open until the writer delivers CALL_END.
	}
	if id == 0 || !e.active || !e.runStarted || e.state.Muted || e.outputOpen {
		return ErrUnavailable
	}
	e.resetOutput()
	e.replyID = id
	e.replyStop = false
	return nil
}

func (e *Engine) ReplyOutput(generation uint64, id uint32, rate int, pcm []int16) error {
	return e.outputSamples(generation, 0, id, rate, pcm)
}

func (e *Engine) EndReply(generation uint64, id uint32) error {
	return e.endOutput(generation, id)
}

// AbortReply invalidates the write/drain context before requesting the purge.
// Stop, mute, or hangup may still win while we wait for the PCM owner.
func (e *Engine) AbortReply(ctx context.Context, generation uint64, id uint32) error {
	player, ok := e.player.(audio.PlaybackPurge)
	if !ok {
		return ErrUnavailable
	}
	e.mu.Lock()
	if generation != e.generation || e.link == nil || !e.active || id == 0 || id != e.replyID {
		e.mu.Unlock()
		return nil
	}
	e.replyID = 0
	e.replyStop = true // Let an in-flight spoken Stop still cancel the call after barge-in.
	e.cancelOutput(skippedOutput)
	e.resetOutput()
	e.outputOpen, e.outputDraining, e.outputReceived, e.responsePending = false, false, false, false
	// Keep the call, capture and armed Stop intact while its reply is purged.
	turn := e.turn
	player.Flush()
	e.publishActivity()
	e.mu.Unlock()
	if err := player.WaitPlaybackPurge(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation != e.generation || e.link == nil || !e.active || e.turn != turn || e.cancelling || e.state.Muted {
		return nil
	}
	return e.send(Command{Kind: "flushed", ReplyID: id})
}
