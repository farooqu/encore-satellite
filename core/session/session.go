// Package session owns one voice session and its privacy boundary. Backend and
// platform adapters depend on this package; it imports neither of them.
package session

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/farooqu/encore-satellite/core/audio"
	"github.com/farooqu/encore-satellite/core/presentation"
	"github.com/farooqu/encore-satellite/core/wake"
)

// Command is a satellite-to-backend action, independent of wire encodings.
type Command struct {
	Kind         string
	Detection    wake.Detection
	PreRollBytes int
	Samples      []int16
	Reason       string
	MonitorID    uint64
	Intercom     bool // monitor_audio belongs to an intercom request
	RequestID    uint64
	WakeReport   wake.Report
}

// Link.Send must copy/enqueue without blocking on I/O, using a bounded queue.
// cancel and monitor_off synchronously revoke their queued capture.
// Native cancel sends cancellation then closes its voice connection; the reader
// reports Disconnect before a replacement may attach.
// Overflow fails the connection, not silently drops audio. Close invalidates
// queued and in-flight network audio and promptly unblocks all transport I/O.
type Link interface {
	Send(Command) error
	Close() error
}

// Event contains only actually supplied upstream presentation data.
type Event struct {
	Kind    string
	Text    string
	Reason  string
	Listen  bool
	Active  bool
	Speaker presentation.Speaker
	Night   *bool
	Timers  []TimerProgress // nil means no valid progress update; empty clears the list
	Ring    presentation.Ring
}

type TimerProgress struct {
	Left time.Duration
	Name string
}

type timerDeadline struct {
	at   time.Time
	name string
}

var (
	ErrUnavailable = errors.New("session: disconnected, muted, busy or awaiting cancelled-stream end")
	ErrStale       = errors.New("session: stale backend connection")
)

type Engine struct {
	mu                              sync.Mutex
	player                          audio.Playback
	state                           presentation.State
	link                            Link
	generation                      uint64
	turn                            uint64
	ringSequence                    uint64
	timerDeadlines                  []timerDeadline
	callTimer                       *time.Timer
	callDeadline                    time.Time
	monitorSerial                   uint64
	monitorVisible                  bool
	intercom                        bool
	invocation                      string
	heardFinal                      bool
	callProgress                    callMilestone
	responsePending                 bool
	outputOwner                     string
	outputAccepted, outputDraining  bool
	outputFailed                    bool
	active, discard                 bool
	outputTimer                     bool
	playbackInterrupted, skipOutput bool
	inputOpen, outputOpen           bool
	outputReceived                  bool
	announcing                      bool
	cancelling                      bool
	runStarted                      bool
	pre                             audio.PreRoll
	lastSequence                    uint64
	lastTime                        time.Duration
	haveFrame                       bool
	output                          context.Context
	cancelOutput                    context.CancelCauseFunc
	localOutput                     context.Context
	wakeModelWait                   chan struct{}
	wakeWordDisabled                bool
	activityHandler                 func(bool)
	voiceActive                     bool
	presentationChanged             func(presentation.State)
	lastPresentation                presentation.State
}

func New(player audio.Playback) *Engine {
	e := &Engine{player: player, state: presentation.State{Backend: "incubator", Phase: "disconnected"}}
	e.resetOutput()
	return e
}

func (e *Engine) Snapshot() presentation.State {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.snapshot()
	s.Ring.Names = slices.Clone(s.Ring.Names)
	return s
}

func (e *Engine) snapshot() presentation.State {
	s := e.state
	s.Generation, s.Turn = e.generation, e.turn
	if !s.Alert {
		s.Ring = presentation.Ring{}
	}
	if len(e.timerDeadlines) != 0 {
		now, row := time.Now(), 0
		for _, deadline := range e.timerDeadlines {
			if left := deadline.at.Sub(now); left > 0 {
				s.Timers[row] = presentation.Timer{Seconds: int64((left-1)/time.Second + 1), Name: deadline.name}
				row++
			}
		}
	}
	if s.Night == "" {
		s.Night = "unknown"
	}
	s.Inhibited = e.link == nil || s.Muted || e.cancelling || e.discard
	s.InputOpen = e.inputOpen && !s.Inhibited
	s.Speaker = presentation.Speaker{}
	if s.Inhibited && e.localOutput == nil && !s.Alert {
		return s
	}
	s.Announcing = e.announcing && !s.Muted
	s.SpeakerActive = e.voiceActive
	s.Active = e.active || e.outputOpen || s.Announcing || s.Alert || s.MonitorID != 0
	s.TalkAllowed = !s.Inhibited && !s.Active
	// This is engine permission only. Incubator additionally checks whether
	// its ordinary model worker has armed and the host reports healthy capture.
	s.WakeAllowed = s.TalkAllowed && !e.wakeWordDisabled
	if e.active || (e.outputOpen && e.outputOwner == "voice") {
		s.Invocation = e.invocation
		s.Speaker = e.state.Speaker
	}
	if e.active {
		s.Accepted = e.runStarted
		if e.inputOpen && (s.Phase == "tentative" || s.Phase == "listening") {
			s.Input = s.Phase
		}
	}
	if e.outputOpen {
		s.Output = presentation.Output{State: "queued", Owner: e.outputOwner, Received: e.outputReceived}
		if e.outputFailed {
			s.Output.State = "failed"
		} else if e.outputAccepted {
			s.Output.State = "playing"
			if e.outputDraining {
				s.Output.State = "draining"
			}
		}
	} else if e.active && e.responsePending {
		s.Output = presentation.Output{State: "queued", Owner: "voice"}
	}
	return s
}

// SetPresentationChanged delivers session snapshots in order under the engine
// lock. The callback must return promptly without calling back into the engine.
// Adapter readiness is not part of this notification.
func (e *Engine) SetPresentationChanged(handler func(presentation.State)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.presentationChanged = handler
	e.lastPresentation = e.snapshot()
}

// SetActivityHandler connects speaker policy to the entire local voice activity,
// including listening, processing, response drain, announcements and alerts.
// The handler runs under the session lock: it must return promptly and must not
// call the engine. It receives current state immediately. Music gain, user mute
// and privacy/stop gates remain the output host's responsibility.
func (e *Engine) SetActivityHandler(handler func(bool)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.activityHandler = handler
	if handler != nil {
		handler(e.voiceActive)
	}
}

func (e *Engine) publishActivity() {
	if e.wakeModelWait != nil && (e.link == nil || e.wakeModelsIdle()) {
		close(e.wakeModelWait)
		e.wakeModelWait = nil
	}
	active := e.active || e.outputOpen || (e.announcing && !e.state.Muted) || e.state.Alert || e.intercom
	if active != e.voiceActive {
		e.voiceActive = active
		if e.activityHandler != nil {
			e.activityHandler(active)
		}
	}
	if e.presentationChanged != nil {
		if state := e.snapshot(); !reflect.DeepEqual(state, e.lastPresentation) {
			e.lastPresentation = state
			state.Ring.Names = slices.Clone(state.Ring.Names)
			e.presentationChanged(state)
		}
	}
}

// Attach returns a connection generation required on every incoming operation.
// A stale reader cannot update presentation or restart audio after replacement.
func (e *Engine) Attach(link Link) (uint64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.link != nil {
		return 0, ErrUnavailable
	}
	e.generation++
	e.link = link
	e.state.Connected = true
	e.state.Phase = "idle"
	if e.state.Muted {
		e.state.Phase = "muted"
	}
	e.state.Reason = ""
	if e.localOutput == nil {
		e.resetOutput()
	}
	e.publishActivity()
	return e.generation, nil
}

func (e *Engine) Disconnect(generation uint64, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation == e.generation {
		e.disconnect(reason)
	}
}

func (e *Engine) disconnect(reason string) {
	e.stopCallTimer()
	e.generation++
	if e.link != nil {
		_ = e.link.Close()
		e.link = nil
	}
	e.cancelOutput(outputFence("session_disconnected"))
	e.localOutput = nil
	e.player.Flush()
	e.pre.Clear()
	e.active, e.discard, e.haveFrame = false, false, false
	e.outputTimer = false
	e.skipOutput = false
	e.inputOpen, e.outputOpen, e.cancelling = false, false, false
	e.runStarted = false
	e.outputReceived = false
	e.announcing = false
	e.monitorVisible, e.intercom = false, false
	e.invocation, e.outputOwner = "", ""
	e.responsePending, e.outputAccepted, e.outputDraining, e.outputFailed = false, false, false, false
	e.timerDeadlines = nil
	e.state = presentation.State{Backend: e.state.Backend, Muted: e.state.Muted, Phase: "disconnected", Reason: reason}
	if e.state.Muted {
		e.state.Phase = "muted"
	}
	e.publishActivity()
}

// SetWakeWordEnabled controls ordinary wake starts, not manual turns or spoken Stop.
func (e *Engine) SetWakeWordEnabled(enabled bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wakeWordDisabled == !enabled {
		return false
	}
	e.wakeWordDisabled = !enabled
	e.pre.Clear()
	return true
}

// SetMuted stops capture and cancels the current call, without dismissing a ring.
// Call cancellation retires the connection: ordinary and cancellation stream ends are
// indistinguishable. A new turn waits for a fresh connection.
// The host must ALSO gate/stop capture immediately at its OS boundary.
func (e *Engine) SetMuted(muted bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.publishActivity()
	if e.state.Muted == muted {
		return
	}
	e.state.Muted = muted
	if muted {
		e.stopCallTimer()
		if e.state.MonitorID != 0 {
			// Hard fence for off-call recording, including blocked writes.
			e.disconnect("monitor_privacy")
			return
		}
		active := e.active || (e.outputOpen && !e.outputTimer && e.localOutput == nil) || e.announcing
		wasCancelling := e.cancelling
		e.cancelling = e.cancelling || active || (e.discard && !e.outputTimer)
		// Leave an owned alert's playback (or its Stop fence) alone. Never
		// reuse an interrupted call's transport to admit an untagged ring.
		if !e.outputTimer || e.cancelling {
			e.cancelOutput(outputFence("mute_fence"))
			e.localOutput = nil
			e.player.Flush()
			e.outputOpen = false
		}
		e.pre.Clear()
		e.haveFrame = false
		e.active, e.inputOpen, e.announcing = false, false, false
		e.state.Heard, e.state.Reply = "", ""
		e.state.Speaker = presentation.Speaker{}
		if e.cancelling {
			e.state.Alert = false
		} else if !e.outputTimer {
			e.resetOutput() // A future ring does not belong to the cancelled output.
		}
		if e.cancelling && !wasCancelling {
			// Also retire interrupted output whose Stop/drain already cleared
			// active ownership. Never wait for a terminal that cannot arrive.
			_ = e.send(Command{Kind: "cancel", Reason: "cancelled"})
		}
	}
	e.updatePrivacyPhase()
}

// Only disconnect can release cancellation ownership.
func (e *Engine) updatePrivacyPhase() {
	if e.state.Muted {
		e.state.Phase = "muted"
	} else if e.link == nil {
		e.state.Phase = "disconnected"
	} else if e.cancelling {
		e.state.Phase = "recovering"
	} else {
		e.state.Phase = "idle"
	}
}

func (e *Engine) Capture(frame audio.Frame) error {
	_, _, err := e.CaptureForModels(frame)
	return err
}

// CaptureForModels labels frames at capture time. A nonzero monitorID allows
// scoring only for that Live Monitor request, never wake actions or pre-roll.
func (e *Engine) CaptureForModels(frame audio.Frame) (modelInput bool, monitorID uint64, err error) {
	if err := frame.Validate(); err != nil {
		return false, 0, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state.Muted || e.cancelling || e.link == nil {
		return false, 0, nil
	}
	if frame.Discontinuity || (e.haveFrame && (frame.Sequence != e.lastSequence+1 || frame.CapturedAt <= e.lastTime)) {
		e.disconnect("capture_discontinuity")
		return false, 0, errors.New("session: capture discontinuity; reconnect required")
	}
	e.lastSequence, e.lastTime, e.haveFrame = frame.Sequence, frame.CapturedAt, true
	if id := e.state.MonitorID; id != 0 {
		if e.monitorVisible {
			err := e.send(Command{Kind: "monitor_audio", Samples: frame.Samples, MonitorID: id, Intercom: e.intercom})
			return err == nil && !e.intercom, id, err
		}
		return false, 0, nil
	}
	if e.inputOpen {
		err := e.send(Command{Kind: "audio", Samples: frame.Samples})
		return err == nil, 0, err
	}
	if !e.active && !e.discard && !e.wakeWordDisabled {
		e.pre.Add(frame.Samples)
	}
	return true, 0, nil
}

// SetMonitor changes off-call recording for the requesting connection only.
// The host must confirm the indicator before any frame is sent.
func (e *Engine) SetMonitor(generation uint64, active, intercom bool, requestID uint64) (id uint64, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.publishActivity()
	if generation != e.generation || e.link == nil {
		return 0, ErrStale
	}
	if requestID != 0 && active {
		// Queue the result before capture can enqueue any monitored PCM.
		defer func() {
			if err == nil || errors.Is(err, ErrUnavailable) {
				if sendErr := e.send(Command{Kind: "monitor_result", MonitorID: id, RequestID: requestID}); sendErr != nil {
					err = sendErr
				}
			}
		}()
	}
	intercom = active && intercom
	leaving := e.intercom && !intercom
	if leaving {
		e.intercom = false
		e.fenceIntercomOutput()
	}
	if e.state.MonitorID != 0 && (!active || leaving || intercom != e.intercom) {
		if err := e.revokeMonitor(); err != nil {
			return 0, err
		}
	}
	if !active || (e.state.MonitorID != 0 && e.intercom == intercom) {
		return e.state.MonitorID, nil
	}
	if e.state.Muted || e.active || e.outputOpen || e.announcing || e.state.Alert || e.cancelling || (e.discard && !leaving) {
		return 0, ErrUnavailable
	}
	e.intercom = intercom
	e.monitorSerial++
	e.state.MonitorID = e.monitorSerial
	e.pre.Clear()
	return e.state.MonitorID, nil
}

func (e *Engine) revokeMonitor() error {
	id := e.state.MonitorID
	if id == 0 {
		return nil
	}
	e.state.MonitorID, e.monitorVisible = 0, false
	return e.send(Command{Kind: "monitor_off", MonitorID: id})
}

func (e *Engine) fenceIntercomOutput() {
	if e.discard {
		return
	}
	if e.outputOpen && e.outputOwner == "intercom" {
		e.resetOutput()
		e.player.Flush()
		e.outputOpen = false
	}
	// MONITOR off is not a playback completion. Discard until the relay's
	// AUDIO_OUT_END so neither late speech nor its terminator can claim Drain.
	e.discard = true
}

// ConfirmMonitor is called only after the host visibly indicates the exact request.
func (e *Engine) ConfirmMonitor(id uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if id != 0 && id == e.state.MonitorID {
		e.monitorVisible = true
	}
}

// HideMonitor ends only the recording whose host indicator was lost.
func (e *Engine) HideMonitor(id uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if id != 0 && id == e.state.MonitorID {
		_ = e.stop()
	}
}

func (e *Engine) StartManual() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.start(wake.Detection{Word: "manual"}, nil)
}

func (e *Engine) Wake(detection wake.Detection) error {
	if err := detection.Validate(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.wakeWordDisabled {
		return ErrUnavailable
	}
	return e.start(detection, e.pre.Snapshot())
}

// WakeState scopes local model execution to its owning backend connection.
// Stop models are armed for the current response, announcements and alerts;
// ordinary models dispatch only while genuinely idle. Confirmed Live Monitor
// owns a separate score-only route. Inference runs outside this lock.
func (e *Engine) WakeState(generation uint64) (listen, stop bool, monitorID uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation != e.generation || e.link == nil || e.state.Muted || e.cancelling {
		return false, false, 0
	}
	stop = e.stopModelArmed()
	if e.state.MonitorID != 0 {
		if e.monitorVisible && !e.intercom {
			return false, stop, e.state.MonitorID
		}
		return false, false, 0
	}
	listen = !e.wakeWordDisabled && e.wakeModelsIdle()
	return
}

func (e *Engine) stopModelArmed() bool {
	// Responding is call-owned and outlives the PCM stream: the app may still
	// be preparing speech or waiting to hang up after the speaker drains.
	return !e.discard && (e.active && e.state.Phase == "speaking" || e.outputOpen || e.announcing || e.state.Alert)
}

// ReportWake rechecks the exact monitor request after asynchronous inference.
func (e *Engine) ReportWake(generation, monitorID uint64, report wake.Report) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation != e.generation || e.link == nil || monitorID != e.state.MonitorID {
		return ErrStale
	}
	if monitorID == 0 || e.state.Muted || !e.monitorVisible || e.intercom {
		return ErrUnavailable
	}
	return e.send(Command{Kind: "wake_report", MonitorID: monitorID, WakeReport: report})
}

// UpdateWakeModelsWhenIdle swaps connection-local model storage between turns,
// including while muted. The update runs under the session lock and must not
// block or call the engine. A busy owner returns a channel to retry on; a stale
// connection returns nil without running the update.
func (e *Engine) UpdateWakeModelsWhenIdle(generation uint64, update func()) <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation != e.generation || e.link == nil {
		return nil
	}
	if e.wakeModelsIdle() {
		update()
		return nil
	}
	if e.wakeModelWait == nil {
		e.wakeModelWait = make(chan struct{})
	}
	return e.wakeModelWait
}

func (e *Engine) wakeModelsIdle() bool {
	return !e.active && !e.outputOpen && !e.announcing && !e.state.Alert && !e.discard && !e.cancelling && !e.intercom && e.state.MonitorID == 0
}

// WakeFor accepts a model result only for the connection that supplied its
// model. Both generation and arming are checked again after inference. Unlike
// host/manual Wake, the reserved stop identity cancels rather than starts a call.
func (e *Engine) WakeFor(generation uint64, detection wake.Detection) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation != e.generation || e.link == nil {
		return ErrStale
	}
	if e.state.Muted || e.discard || e.state.MonitorID != 0 {
		return ErrUnavailable
	}
	if detection.Word == "stop" {
		if !e.stopModelArmed() {
			return ErrUnavailable
		}
		return e.stop()
	}
	if err := detection.Validate(); err != nil {
		return err
	}
	if e.wakeWordDisabled || e.announcing || e.state.Alert {
		return ErrUnavailable
	}
	return e.start(detection, e.pre.Snapshot())
}

func (e *Engine) start(detection wake.Detection, pre []int16) error {
	if e.state.Muted || e.cancelling || e.link == nil || e.active || e.outputOpen || e.discard || e.state.MonitorID != 0 {
		return ErrUnavailable
	}
	e.resetOutput()
	e.state.Heard, e.state.Reply, e.state.Reason = "", "", ""
	e.heardFinal, e.callProgress = false, callStarted
	e.state.Speaker = presentation.Speaker{}
	e.turn++
	e.invocation = "wake"
	if detection.Word == "manual" || detection.Word == "follow_up" {
		e.invocation = detection.Word
	}
	e.responsePending = false
	e.state.Phase = "tentative"
	if detection.Word == "manual" || detection.Word == "follow_up" {
		e.state.Phase = "listening"
	}
	e.active = true
	e.inputOpen = true
	e.runStarted = false
	e.outputReceived = false
	e.pre.Clear()
	e.publishActivity() // Duck before the backend can begin capture or respond.
	turn := e.turn
	e.callDeadline = time.Now().Add(callTimeout)
	e.callTimer = time.AfterFunc(callTimeout, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		// Stop may race with an already-started timer callback. It must not
		// end a different call, including an immediate follow-up.
		if !e.active || e.turn != turn {
			return
		}
		if remaining := time.Until(e.callDeadline); remaining > 0 {
			e.callTimer.Reset(remaining)
			return
		}
		_ = e.stopOutput("timeout")
	})
	if err := e.send(Command{Kind: "start", Detection: detection, PreRollBytes: len(pre) * 2}); err != nil {
		return err
	}
	for len(pre) > 0 {
		n := min(len(pre), audio.MaxSamples)
		if err := e.send(Command{Kind: "audio", Samples: pre[:n]}); err != nil {
			return err
		}
		pre = pre[n:]
	}
	return nil
}

const callTimeout = 30 * time.Second

type callMilestone uint8

const (
	callStarted callMilestone = iota
	callProcessing
	callRecognized
	callResponding
)

// The app can skip milestones. Duplicates and late earlier events still carry
// presentation data, but only forward progress buys another window.
func (e *Engine) noteCallProgress(milestone callMilestone) {
	if e.runStarted && milestone > e.callProgress {
		e.callProgress = milestone
		e.callDeadline = time.Now().Add(callTimeout)
	}
}

// During playback, only successful speaker writes for the accepted reply buy
// more time, not captions or merely starting a write or drain.
func (e *Engine) noteReplyPlayback() {
	if e.active && e.runStarted && e.state.Phase == "speaking" && e.outputOwner == "voice" {
		e.callDeadline = time.Now().Add(callTimeout)
	}
}

func (e *Engine) stopCallTimer() {
	if e.callTimer != nil {
		e.callTimer.Stop()
		e.callTimer = nil
	}
}

// Stop silences locally before notifying the peer; late output and presentation
// cannot revive the cancelled call. Native calls/announcements retire their
// connection, just like mute; timer-only cancellation keeps its own end fence.
func (e *Engine) Stop() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.stop()
}

// SetPlaybackInterrupted handles host audio focus, not a user's Stop action.
func (e *Engine) SetPlaybackInterrupted(interrupted bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.playbackInterrupted = interrupted
	if !interrupted {
		return
	}
	if !e.state.Alert {
		_ = e.stop()
		return
	}
	e.skipOpenOutput()
	e.publishActivity()
}

const skippedOutput = outputFence("output_skipped")

// Discard the rest of this PCM segment without acknowledging a drain. The
// peer still owns the ring, and the next segment can play if the gate allows.
func (e *Engine) skipOpenOutput() {
	if !e.outputOpen {
		return
	}
	e.cancelOutput(skippedOutput)
	e.resetOutput()
	e.player.Flush()
	e.outputOpen, e.outputTimer, e.skipOutput = false, false, !e.outputDraining
}

// StopAlert ignores a dismissal for an alert that has already ended or been replaced.
func (e *Engine) StopAlert(sequence uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.state.Alert || sequence != e.state.Ring.Sequence {
		return
	}
	if e.outputTimer {
		_ = e.stopOutput("cancelled")
		return
	}
	// Before or between PCM streams, dismiss the alert without flushing
	// another owner or turning an unrelated voice interaction into a cancel.
	e.state.Alert = false
	e.publishActivity()
	_ = e.send(Command{Kind: "stop_alert"})
}

// StopTurn ignores a dismiss action from an older presentation.
func (e *Engine) StopTurn(generation, turn uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if generation == e.generation && turn == e.turn && e.active {
		_ = e.stop()
	}
}

func (e *Engine) stop() error {
	if e.intercom {
		if e.state.MonitorID == 0 { // local Stop already notified the peer
			return nil
		}
		e.fenceIntercomOutput()
		e.publishActivity()
		if err := e.revokeMonitor(); err != nil {
			return err
		}
		return e.send(Command{Kind: "intercom_end"})
	}
	if e.state.MonitorID != 0 {
		e.disconnect("monitor_stopped")
		return nil
	}
	return e.stopOutput("cancelled")
}

func (e *Engine) stopOutput(reason string) error {
	e.stopCallTimer()
	alert := e.state.Alert
	announcing := e.announcing && !e.state.Muted
	localOnly := e.localOutput != nil && !e.active && !announcing
	// A timer-only stream has an unambiguous dismissal. Calls and announcements
	// do not: an ordinary end/HANGUP may already be buffered before Stop.
	retire := !e.cancelling &&
		(e.active || announcing || (e.outputOpen && !e.outputTimer && !localOnly))
	e.cancelOutput(outputFence("session_stop"))
	e.localOutput = nil
	e.player.Flush()
	e.pre.Clear()
	e.discard = e.discard || e.active || announcing || (e.outputOpen && !localOnly)
	e.cancelling = e.cancelling || retire
	e.active = false
	if !e.state.Muted {
		e.announcing = false
	}
	e.inputOpen, e.outputOpen = false, false
	e.state.Heard, e.state.Reply, e.state.Alert = "", "", false
	e.state.Speaker = presentation.Speaker{}
	e.responsePending = false
	e.state.Reason = reason
	e.state.Phase = "idle"
	if e.link == nil {
		e.state.Phase = "disconnected"
	}
	if e.state.Muted {
		e.state.Phase = "muted"
	}
	if e.cancelling {
		e.updatePrivacyPhase()
	} else if !e.discard {
		// Idle Stop has no cancelled owner to await.
		e.resetOutput()
	}
	e.publishActivity()
	// Only an explicit Stop dismisses timers, not a call deadline.
	if alert && reason == "cancelled" {
		if err := e.send(Command{Kind: "stop_alert"}); err != nil {
			return err
		}
	}
	if retire {
		return e.send(Command{Kind: "cancel", Reason: reason})
	}
	return nil
}

func (e *Engine) Handle(generation uint64, event Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.publishActivity()
	if generation != e.generation || e.link == nil {
		return ErrStale
	}
	if event.Kind == "timer_progress" {
		// Countdown snapshots change independently of voice turns and mic privacy.
		if event.Timers != nil {
			now := time.Now()
			e.timerDeadlines = e.timerDeadlines[:0]
			for _, timer := range event.Timers[:min(len(event.Timers), presentation.TimerSlots)] {
				e.timerDeadlines = append(e.timerDeadlines, timerDeadline{at: now.Add(timer.Left), name: timer.Name})
			}
		}
		return nil
	}
	// Area visual policy is connection scoped, not turn scoped. It can update
	// during mute/cancellation but never from an old reader.
	if event.Kind == "night" {
		if event.Night != nil {
			e.state.Night = "off"
			if *event.Night {
				e.state.Night = "on"
			}
		}
		return nil
	}
	if e.cancelling {
		return nil
	}
	if event.Kind == "announcement" {
		// Ring and announcement PCM have no stream identifiers and can overlap.
		// Track ownership even during mute or while discarding a stopped ring.
		e.announcing = event.Active
		if e.state.Muted && e.announcing && e.outputTimer {
			e.skipOpenOutput()
		}
		return nil
	}
	if e.state.Muted && event.Kind != "timer_ringing" && event.Kind != "timer_stopped" {
		return nil
	}
	if event.Kind == "error" {
		e.disconnect(event.Reason)
		return nil
	}
	if event.Kind == "hangup" {
		rejected := event.Reason == "answered_elsewhere" || event.Reason == "wake_rejected"
		if event.Listen {
			// HANGUP has no turn ID. A listen handoff belongs only to the
			// current accepted response, never to idle or a new answer turn.
			ready := e.runStarted && e.state.Phase == "speaking" && !e.outputOpen && !e.discard
			if !e.active || (!rejected && !ready) {
				return nil
			}
		}
		e.stopCallTimer()
		e.active = false
		e.inputOpen = false
		e.responsePending = false
		e.pre.Clear()
		e.state.Phase, e.state.Reason = "idle", event.Reason
		// Incubator owns election. A losing candidate returns quietly; its
		// evidence was already sent without any local peer pre-election.
		if rejected {
			e.state.Speaker = presentation.Speaker{}
			// HANGUP ends the call, not the healthy native connection. Closing
			// it here makes ordinary wake rejection trigger upstream backoff.
			e.cancelOutput(outputFence("native_hangup"))
			e.player.Flush()
			e.outputOpen, e.outputReceived = false, false
			if !e.discard {
				e.outputTimer = false
			}
			e.state.Heard, e.state.Reply = "", ""
			e.resetOutput()
			return nil
		}
		if event.Listen {
			return e.start(wake.Detection{Word: "follow_up"}, nil)
		}
		return nil
	}
	if event.Kind == "timer_stopped" && e.outputTimer {
		// A ring stopped here or in another room can omit AUDIO_OUT_END.
		// Clear only the ring's playback and fence, never another stream's.
		e.resetOutput()
		if e.outputOpen {
			e.player.Flush()
		}
		e.outputOpen, e.discard, e.outputTimer = false, false, false
	}
	if e.discard {
		return nil
	}
	switch event.Kind {
	case "timer_ringing":
		e.ringSequence++
		e.state.Alert = true
		e.state.Ring = event.Ring
		e.state.Ring.Names = slices.Clone(event.Ring.Names)
		e.state.Ring.Sequence = e.ringSequence
	case "timer_stopped":
		e.state.Alert = false
		if !e.announcing {
			e.skipOutput = false // A cancelled ring may omit AUDIO_OUT_END.
		}
	case "listening":
		if e.active {
			e.runStarted = true
			e.state.Phase = "listening"
			e.state.Speaker = presentation.Speaker{}
		}
	case "processing":
		// Incubator repeats processing to replace speaker attribution. A late
		// metadata event must not turn an output/failed turn back into input work.
		if !e.active {
			break
		}
		if e.outputOpen || e.state.Phase == "speaking" || e.state.Phase == "error" {
			break
		}
		e.noteCallProgress(callProcessing)
		e.state.Phase = "working"
		e.state.Speaker = event.Speaker
	case "transcript":
		// A local CALL_START is not acceptance, and final recognition wins.
		if e.active && e.runStarted && !e.heardFinal && e.state.Phase != "speaking" && e.state.Phase != "error" {
			e.state.Heard = event.Text
		}
	case "recognized":
		if e.active {
			e.noteCallProgress(callRecognized)
			e.state.Heard = event.Text
			e.heardFinal = true
		}
	case "responding":
		if e.active {
			e.noteCallProgress(callResponding)
			e.state.Phase, e.state.Reply = "speaking", event.Text
			e.responsePending = !e.outputOpen
		}
	case "reply_chunk":
		// Speaking is set by responding, not PCM. Chunks may outlast drain.
		if e.active && e.runStarted && e.state.Phase == "speaking" {
			e.state.Reply += event.Text
		}
	case "not_recognized", "wake_rejected":
		if e.active {
			if event.Kind == "not_recognized" {
				e.state.Heard = event.Text
				e.heardFinal = true
			}
			e.state.Phase, e.state.Reason = "error", event.Kind
			e.state.Speaker = presentation.Speaker{}
		}
	}
	return nil
}

// Output and EndOutput are called serially by a backend reader. They release the
// state lock during blocking playback so Stop/mute never queue behind a drain.
func (e *Engine) Output(generation uint64, samples []int16) error {
	return e.OutputAtRate(generation, audio.SampleRate, samples)
}

func (e *Engine) Supports48k() bool {
	_, ok := e.player.(audio.Playback48k)
	return ok
}

func (e *Engine) OutputAtRate(generation uint64, rate int, samples []int16) error {
	return e.outputSamples(generation, 0, rate, samples)
}

// OutputIntercom admits queued relay PCM only for its original monitor request.
func (e *Engine) OutputIntercom(generation, monitorID uint64, rate int, samples []int16) error {
	return e.outputSamples(generation, monitorID, rate, samples)
}

func (e *Engine) outputSamples(generation, monitorID uint64, rate int, samples []int16) error {
	if len(samples) == 0 || len(samples) > 2048 {
		return errors.New("session: invalid output block")
	}
	write := e.player.Write
	if rate != audio.SampleRate {
		p, ok := e.player.(audio.Playback48k)
		if rate != 48000 || !ok {
			return errors.New("session: unsupported output sample rate")
		}
		write = p.Write48k
	}
	e.mu.Lock()
	if generation != e.generation || e.link == nil {
		e.mu.Unlock()
		return ErrStale
	}
	if monitorID != 0 && (!e.intercom || e.state.MonitorID != monitorID) {
		e.mu.Unlock()
		return nil
	}
	if e.localOutput != nil {
		e.mu.Unlock()
		return nil
	}
	if !e.cancelling && !e.discard && e.state.Alert && (e.playbackInterrupted || (e.state.Muted && e.announcing)) {
		e.skipOutput = true
	}
	if e.cancelling || e.skipOutput || e.playbackInterrupted || (e.state.Muted && (!e.state.Alert || e.announcing)) {
		e.mu.Unlock()
		return nil
	}
	// A local CALL_START does not authorize PCM from an old upstream task.
	// Outside an accepted call, only explicitly owned native streams may play.
	if (e.active && !e.runStarted) || (!e.active && !e.state.Alert && !e.announcing && !(e.intercom && e.state.MonitorID != 0)) {
		e.mu.Unlock()
		return nil
	}
	ctx, discard := e.output, e.discard
	if !discard {
		e.openOutput()
		e.outputReceived = true
	}
	e.publishActivity()
	e.mu.Unlock()
	if discard {
		return nil
	}
	err := write(ctx, samples)
	e.mu.Lock()
	defer e.mu.Unlock()
	if context.Cause(ctx) == skippedOutput {
		return nil // A host interruption must not turn an abandoned write into a link error.
	}
	if monitorID != 0 && (ctx != e.output || e.state.MonitorID != monitorID) {
		return nil // A retired relay write cannot fail the new stream or link.
	}
	if generation == e.generation && e.cancelling {
		return nil // Let the cancellation writer send CALL_END before closing.
	}
	// A blocked Write can finish after Stop, mute or connection replacement.
	// It must not reassert playback in the newer presentation.
	if generation == e.generation && ctx == e.output && e.outputOpen && !e.discard {
		if err == nil {
			e.outputAccepted = true
			if ctx.Err() == nil {
				e.noteReplyPlayback()
			}
		} else {
			e.outputFailed = true
		}
		e.publishActivity()
	}
	return err
}

func (e *Engine) EndOutput(generation uint64) error {
	e.mu.Lock()
	if generation != e.generation || e.link == nil {
		e.mu.Unlock()
		return ErrStale
	}
	if e.localOutput != nil {
		e.mu.Unlock()
		return nil
	}
	if e.skipOutput {
		e.skipOutput = false
		e.mu.Unlock()
		return nil
	}
	if e.cancelling || (e.state.Muted && !e.outputTimer) {
		e.mu.Unlock()
		return nil
	}
	e.responsePending = false
	if !e.outputOpen && !e.discard {
		e.mu.Unlock()
		return nil
	}
	ctx, discarded := e.output, e.discard
	e.outputDraining = !discarded
	e.mu.Unlock()
	var err error
	if !discarded {
		err = e.player.Drain(ctx)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	defer e.publishActivity()
	if generation != e.generation || e.link == nil {
		return ErrStale
	}
	if ctx != e.output || e.cancelling {
		return nil
	}
	e.outputOpen, e.outputTimer = false, false
	if ctx.Err() != nil || discarded || e.discard {
		e.discard = false
		e.resetOutput()
		return nil // Cancelled samples were not played: never claim they drained.
	}
	if err != nil {
		e.disconnect("playback_failed")
		return err
	}
	return e.send(Command{Kind: "drained"})
}

func (e *Engine) openOutput() {
	if !e.outputOpen {
		// Ownership lasts through cancellation until the stream's boundary;
		// HANGUP or a later timer event cannot relabel an open voice stream.
		e.outputTimer = e.state.Alert && !e.active && !e.announcing
		e.outputOwner = "voice"
		if e.outputTimer {
			e.outputOwner = "alert"
		} else if e.announcing && !e.active {
			e.outputOwner = "announcement"
		} else if e.intercom && !e.active {
			e.outputOwner = "intercom"
		}
		e.outputAccepted, e.outputDraining, e.outputFailed = false, false, false
		e.outputReceived = false
		e.responsePending = false
		if e.outputOwner != "voice" {
			e.state.Speaker = presentation.Speaker{}
		}
		e.outputOpen = true
	}
}

func (e *Engine) resetOutput() {
	if e.cancelOutput != nil {
		e.cancelOutput(nil)
	}
	e.localOutput = nil
	e.output, e.cancelOutput = context.WithCancelCause(context.Background())
}

func (e *Engine) send(command Command) error {
	if e.link == nil {
		return ErrUnavailable
	}
	if err := e.link.Send(command); err != nil {
		e.disconnect("transport_failed")
		return err
	}
	return nil
}
