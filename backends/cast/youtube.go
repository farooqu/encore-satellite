package cast

import (
	"context"
	"log/slog"
	"math"
	"strings"
)

type youtubeItem struct {
	videoID, credential string
}

type youtubeSession struct {
	id, screenID string
	ctx          context.Context
	cancel       context.CancelFunc
	ready        chan struct{}
	feedback     chan struct{}
	pending      loungeFeedback
	resolve      context.CancelFunc
	navigation   context.CancelFunc
	queue        []string
	index        int // index in the YouTube playlist, including single-item windows
	queueBase    int
	list, params string
	remote       []string
	loop         string
	item         youtubeItem
	output       Playback
	state        string
	idleReason   string
	position     float64
	duration     float64
}

// Playback is the desired state of the local decoder. An empty URL releases
// the previous source, even when the next selection is still resolving. The
// generation and seek version reject results from obsolete Android callbacks.
type Playback struct {
	Generation int64   `json:"generation"`
	URL        string  `json:"url"`
	Title      string  `json:"title"`
	Artist     string  `json:"artist"`
	Playing    bool    `json:"playing"`
	PlayIntent int64   `json:"playIntent"`
	Seek       int64   `json:"seek"`
	PositionMS int64   `json:"positionMs"`
	Volume     float64 `json:"volume"`
}

func (s *Server) Playback() Playback {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.app == nil {
		return Playback{}
	}
	p := s.app.output
	if !s.muted {
		p.Volume = s.level
	}
	return p
}

// ReportPlayback updates both sender protocols from actual decoder state.
func (s *Server) ReportPlayback(generation, seek int64, state string, positionMS int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.app
	if a == nil || a.output.URL == "" || generation != a.output.Generation || seek != a.output.Seek {
		return
	}
	switch state {
	case "ENDED":
		autoplay := a.output.Playing
		a.output.Playing = false
		a.output.URL = ""
		if positionMS >= 0 {
			a.position = float64(positionMS) / 1000
		}
		a.state, a.idleReason = "IDLE", "FINISHED"
		s.changed(a)
		if autoplay {
			s.navigate(a, 1, true)
		}
		return
	case "ERROR":
		a.output.Playing = false
		a.output.URL = ""
		a.state, a.idleReason = "IDLE", "ERROR"
		s.changed(a)
		return
	case "PLAYING", "PAUSED", "BUFFERING":
		if state == "PLAYING" && !a.output.Playing {
			return // a pause arrived after the host took its snapshot
		}
		if positionMS >= 0 {
			a.position = float64(positionMS) / 1000
		}
		if a.state != state {
			a.state = state
			s.changed(a)
		}
	}
}

// ControlPlayback routes local tablet controls through the same queue as the phone.
func (s *Server) ControlPlayback(command string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.app; a != nil {
		switch command {
		case "next":
			s.navigate(a, 1, false)
		case "previous":
			s.navigate(a, -1, false)
		case "play", "pause", "stop":
			s.control(a, strings.ToUpper(command))
		}
	}
}

func (s *Server) changed(a *youtubeSession) {
	a.dirty(loungeState)
	s.broadcastMedia(a)
}

func (s *Server) selectItem(a *youtubeSession, item youtubeItem, index int, time float64) {
	if !validVideoID(item.videoID) {
		return
	}
	if a.resolve != nil {
		a.resolve()
	}
	if a.navigation != nil {
		a.navigation()
		a.navigation = nil
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.resolve = cancel
	s.serial++
	generation := s.serial
	a.item, a.index, a.position, a.duration = item, index, time, 0
	a.state, a.idleReason = "BUFFERING", ""
	a.output = Playback{Generation: generation, Playing: true, PositionMS: int64(time * 1000)}
	a.dirty(loungeNowPlaying | loungeLoop)
	s.changed(a)
	go func() {
		defer cancel()
		stream, err := s.youtube.resolve(ctx, item)
		s.mu.Lock()
		defer s.mu.Unlock()
		if ctx.Err() != nil || s.app != a || a.output.Generation != generation {
			return
		}
		if err != nil {
			slog.Warn("Cast YouTube Music could not resolve audio", "error", err)
			a.output.Playing = false
			a.state, a.idleReason = "IDLE", "ERROR"
		} else {
			a.output.URL, a.output.Title, a.output.Artist, a.duration = stream.url, stream.title, stream.artist, stream.duration
		}
		a.dirty(loungeNowPlaying)
		s.changed(a)
	}()
}

func (s *Server) seek(a *youtubeSession, time float64) {
	if a.item.videoID == "" || time < 0 || time > maxMediaTime || math.IsNaN(time) {
		return
	}
	if a.duration > 0 {
		time = min(time, a.duration)
	}
	a.output.Seek++
	a.output.PositionMS = int64(time * 1000)
	a.position = time
	s.changed(a)
}

func (s *Server) control(a *youtubeSession, command string) {
	if a.item.videoID == "" {
		return
	}
	switch command {
	case "PLAY":
		if a.state == "IDLE" {
			s.selectItem(a, a.item, a.index, 0)
			return
		}
		a.output.Playing = true
		a.output.PlayIntent++
	case "PAUSE":
		a.output.Playing = false
		if a.navigation != nil {
			a.navigation()
			a.navigation = nil
		}
	case "STOP":
		if a.resolve != nil {
			a.resolve()
		}
		if a.navigation != nil {
			a.navigation()
			a.navigation = nil
		}
		s.serial++
		a.output = Playback{Generation: s.serial}
		a.item, a.queue, a.index, a.list, a.params = youtubeItem{}, nil, -1, "", ""
		a.position, a.duration = 0, 0
		a.state, a.idleReason = "IDLE", "CANCELLED"
		a.dirty(loungeNowPlaying)
	}
	s.changed(a)
}

func (s *Server) navigate(a *youtubeSession, direction int, ended bool) {
	if a.item.videoID == "" {
		return
	}
	if ended && a.loop == "LOOP_MODE_ONE" {
		s.selectItem(a, a.item, a.index, 0)
		return
	}
	slot := a.index - a.queueBase + direction
	if slot == len(a.queue) && a.loop == "LOOP_MODE_ALL" && a.queueBase == 0 && len(a.queue) > 1 {
		slot = 0
	}
	if slot >= 0 && slot < len(a.queue) && validVideoID(a.queue[slot]) {
		s.selectItem(a, youtubeItem{videoID: a.queue[slot]}, a.queueBase+slot, 0)
		return
	}
	// Mobile can send just a selected item with playlist context; use YouTube's
	// MDX endpoint for a neighbor rather than guessing an item from the title.
	if a.navigation != nil {
		a.navigation()
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.navigation = cancel
	current, list, params, index := a.item, a.list, a.params, a.index
	remote := append([]string(nil), a.remote...)
	go func() {
		defer cancel()
		next, nextIndex := s.youtube.neighbor(ctx, current, list, params, index, direction, remote)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.app == a && ctx.Err() == nil {
			a.navigation = nil
			if next.videoID != "" {
				a.queue = []string{next.videoID}
				a.queueBase = nextIndex
				s.selectItem(a, next, nextIndex, 0)
			}
		}
	}()
}

const maxMediaTime = 30 * 24 * 60 * 60 // bound the conversion to decoder time

func validVideoID(id string) bool {
	return len(id) == 11 && strings.IndexFunc(id, func(c rune) bool {
		return !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	}) < 0
}
